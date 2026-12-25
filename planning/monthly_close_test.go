package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func countMonthlyCloseRows(t *testing.T, h *Household) (current int, revisions int) {
	t.Helper()
	err := h.db.View(context.Background(), func(tx household.Reader) error {
		curRows, err := tx.Scan(monthlyCloseCollection, household.ScanOptions{})
		if err != nil {
			return err
		}
		revRows, err := tx.Scan(monthlyCloseRevisionCollection, household.ScanOptions{})
		if err != nil {
			return err
		}
		current = len(curRows)
		revisions = len(revRows)
		return nil
	})
	if err != nil {
		t.Fatalf("countMonthlyCloseRows: %v", err)
	}
	return current, revisions
}

func findMonthlyCloseGate(t *testing.T, gates []MonthlyCloseGateResult, code string) MonthlyCloseGateResult {
	t.Helper()
	for _, g := range gates {
		if g.Code == code {
			return g
		}
	}
	t.Fatalf("gate %q not found in %+v", code, gates)
	return MonthlyCloseGateResult{}
}

func assertCanonicalGateOrder(t *testing.T, gates []MonthlyCloseGateResult) {
	t.Helper()
	wantOrder := monthlyCloseCanonicalGateOrder()
	if len(gates) != len(wantOrder) {
		t.Fatalf("len(gates) = %d, want %d", len(gates), len(wantOrder))
	}
	for i, wantCode := range wantOrder {
		if gates[i].Code != wantCode {
			t.Fatalf("gates[%d].Code = %q, want %q", i, gates[i].Code, wantCode)
		}
		wantBlocking := i < 4
		if gates[i].Blocking != wantBlocking {
			t.Fatalf("gates[%d] (%s) Blocking = %v, want %v", i, wantCode, gates[i].Blocking, wantBlocking)
		}
		if strings.TrimSpace(gates[i].Message) == "" {
			t.Fatalf("gates[%d] (%s) has blank message", i, wantCode)
		}
	}
}

func seedWorkedCase1Household(t *testing.T, h *Household) {
	t.Helper()
	ctx := context.Background()

	// Active C0 provenance records (HouseholdEntity + DocumentRef).
	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		Payload: HouseholdEntity{
			ID:          "person-alex",
			Kind:        HouseholdEntityPerson,
			DisplayName: "Alex Example",
		},
		EffectiveAt: "2026-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
		Payload: DocumentRef{
			ID:            "doc-june-close-2026",
			Kind:          DocumentKindStatement,
			Title:         "June 2026 Monthly Close Packet",
			URI:           "file:///vault/2026-06-close.pdf",
			SHA256:        strings.Repeat("a", 64),
			EffectiveDate: "2026-06-30",
		},
		EffectiveAt: "2026-06-30",
	}); err != nil {
		t.Fatalf("SaveDocumentRef: %v", err)
	}

	// Opening Budget cash on 2026-06-01 ($10,000.00) and checking-1 June posting (-$300.00).
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(1000000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "jun-groceries",
		Destination: "checking-1",
		Date:        "2026-06-15",
		Amount:      USDFromCents(-30000),
		Payee:       "Corner Market",
		Category:    "groceries",
	}); err != nil {
		t.Fatalf("SaveManualPosting(checking-1): %v", err)
	}

	// Saved card closing on day 25, paying on day 20 next month (statement closing 2026-06-25 -> payment month 2026-07).
	if _, err := h.SaveCard(ctx, SaveCardRequest{
		ID:         "card-1",
		Name:       "Everyday Rewards",
		ClosingDay: 25,
		PaymentDay: 20,
	}); err != nil {
		t.Fatalf("SaveCard: %v", err)
	}

	// Taxable brokerage holding VTI as of 2026-06-30.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-1",
			Name:        "Taxable Brokerage",
			Owners:      []string{"alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     KnownBalance(USDFromCents(5000000)),
			Holdings: []InvestmentHolding{
				{
					Name:       "Total Stock Market ETF",
					Symbol:     "VTI",
					Value:      USDFromCents(5000000),
					AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}

	// Active HouseholdMandate effective 2026-05-01.
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload: HouseholdMandate{
			CashReserveFloor:    USDFromCents(500000),
			CashReserveTarget:   USDFromCents(800000),
			MonthlyInvestTarget: USDFromCents(0),
			MaxSingleStockBps:   2000,
			AlertMaterialityUSD: USDFromCents(10000),
			TaxPriorityOrder:    []string{"401k_match", "hsa", "taxable_brokerage"},
			AllocationTargets: []MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 10000, BandBps: 500},
			},
		},
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	// Sole active scenario "default" for optional reviewSummary.
	plan := loadDeadlineSamplePlan(t)
	if _, err := h.CreateScenario(ctx, "default", plan); err != nil {
		t.Fatalf("CreateScenario(default): %v", err)
	}
}

func saveTestQuote(t *testing.T, h *Household, symbol string, priceStr string, asOfUTC string) {
	t.Helper()
	price, err := ParseUnitPrice(priceStr)
	if err != nil {
		t.Fatalf("ParseUnitPrice(%q): %v", priceStr, err)
	}
	ts, err := time.Parse(time.RFC3339, asOfUTC)
	if err != nil {
		t.Fatalf("time.Parse(%q): %v", asOfUTC, err)
	}
	if _, err := h.SaveQuotes(context.Background(), []QuoteObservation{{
		Symbol: symbol,
		Price:  price,
		AsOf:   ts,
		Source: "test-feed",
	}}); err != nil {
		t.Fatalf("SaveQuotes(%s @ %s): %v", symbol, asOfUTC, err)
	}
}

// TestMonthlyClose_WorkedCase1_EndToEnd verifies Worked Case 1 across both
// memory and SQLite stores:
//   - asOf = 2026-06-29 -> status "open" with "month_still_open", CloseMonth fails at /asOf
//   - asOf = 2026-07-02 with 8d stale quote (2026-06-22 vs 7d limit) -> "needs_reconciliation"
//   - adjacent +1d quote boundary (2026-06-23, 7d <= 7d), reconciled checking-1,
//     known $0.00 card statement, and reconciled Budget month -> "ready"
//   - month-end quote (2026-06-30) evaluated on asOf = 2026-07-15 -> still "ready"
//   - atomic CloseMonth writes immutable revision 1 with C0 provenance & passes Verify
//   - repeat CloseMonth fails with ErrAlreadyExists (zero mutation)
//   - post-close July bank posting flips changedSinceClose = true with
//     changedDomainsSinceClose = ["bank"] while closedRecord stays byte-identical.
func TestMonthlyClose_WorkedCase1_EndToEnd(t *testing.T) {
	ctx := context.Background()
	maxAge7 := 7

	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)
			seedWorkedCase1Household(t, h)

			// Step 1: asOf = 2026-06-29 (1 day before monthEnd 2026-06-30) -> "open".
			openRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month:           "2026-06",
				AsOf:            "2026-06-29",
				QuoteMaxAgeDays: &maxAge7,
				SweepAccountID:  "brok-1",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(open): %v", err)
			}
			assertCanonicalGateOrder(t, openRes.Gates)
			if openRes.Status != MonthlyCloseStatusOpen {
				t.Fatalf("status = %q, want %q", openRes.Status, MonthlyCloseStatusOpen)
			}
			if openRes.CanClose {
				t.Fatalf("canClose = true on open month, want false")
			}
			if len(openRes.Blockers) == 0 || openRes.Blockers[0] != "month_still_open" {
				t.Fatalf("blockers = %v, want first element month_still_open", openRes.Blockers)
			}
			if openRes.MonthStart != "2026-06-01" || openRes.MonthEnd != "2026-06-30" {
				t.Fatalf("month bounds = %s..%s, want 2026-06-01..2026-06-30", openRes.MonthStart, openRes.MonthEnd)
			}
			if openRes.ClosedRecord != nil {
				t.Fatalf("closedRecord must be nil when status is open")
			}

			// CloseMonth on open month fails at /asOf with zero mutation.
			if _, err := h.CloseMonth(ctx, CloseMonthRequest{
				Month:           "2026-06",
				AsOf:            "2026-06-29",
				QuoteMaxAgeDays: &maxAge7,
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("CloseMonth(open) err = %v, want ErrInvalidInput", err)
			} else if ptr, ok := InputPointer(err); !ok || ptr != "/asOf" {
				t.Fatalf("CloseMonth(open) pointer = (%q, %v), want /asOf", ptr, ok)
			}
			if cur, revs := countMonthlyCloseRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("CloseMonth(open) mutated store: cur=%d revs=%d", cur, revs)
			}

			// Step 2: Satisfy Budget close, bank reconciliation, and known $0.00 card statement,
			// but save an 8-day-old VTI quote (2026-06-22 vs 2026-06-30 -> 8d > 7d).
			if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(970000), ""); err != nil {
				t.Fatalf("ReconcileMonth(2026-06): %v", err)
			}
			bankCloseAmt := USDFromCents(970000)
			if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
				Destination: "checking-1",
				Date:        "2026-06-30",
				Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
				BankClose:   &bankCloseAmt,
			}); err != nil {
				t.Fatalf("FinishBankReconciliation(checking-1): %v", err)
			}
			// Known $0.00 card statement for 2026-07 payment month (closes 2026-06-25).
			if _, err := h.SaveCardStatement(ctx, SaveCardStatementRequest{
				CardID:       "card-1",
				PaymentMonth: "2026-07",
				Amount:       USDFromCents(0),
			}); err != nil {
				t.Fatalf("SaveCardStatement($0.00): %v", err)
			}
			saveTestQuote(t, h, "VTI", "280.50", "2026-06-22T20:00:00Z")

			staleRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month:           "2026-06",
				AsOf:            "2026-07-02",
				QuoteMaxAgeDays: &maxAge7,
				SweepAccountID:  "brok-1",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(stale quote): %v", err)
			}
			assertCanonicalGateOrder(t, staleRes.Gates)
			if staleRes.Status != MonthlyCloseStatusNeedsReconciliation {
				t.Fatalf("status = %q, want %q", staleRes.Status, MonthlyCloseStatusNeedsReconciliation)
			}
			if staleRes.CanClose {
				t.Fatalf("canClose = true with stale quote, want false")
			}
			if !slices.Equal(staleRes.Blockers, []string{MonthlyCloseGateQuoteFreshness}) {
				t.Fatalf("blockers = %v, want [quote_freshness]", staleRes.Blockers)
			}
			if g := findMonthlyCloseGate(t, staleRes.Gates, MonthlyCloseGateBudgetClose); g.Status != MonthlyCloseGateStatusPass {
				t.Fatalf("budget_close = %+v, want pass", g)
			}
			if g := findMonthlyCloseGate(t, staleRes.Gates, MonthlyCloseGateBankReconciliation); g.Status != MonthlyCloseGateStatusPass {
				t.Fatalf("bank_reconciliation = %+v, want pass", g)
			}
			if g := findMonthlyCloseGate(t, staleRes.Gates, MonthlyCloseGateCardStatements); g.Status != MonthlyCloseGateStatusPass {
				t.Fatalf("card_statements = %+v, want pass (known $0.00)", g)
			}
			if g := findMonthlyCloseGate(t, staleRes.Gates, MonthlyCloseGateQuoteFreshness); g.Status != MonthlyCloseGateStatusFail {
				t.Fatalf("quote_freshness = %+v, want fail (8d > 7d)", g)
			}

			// CloseMonth on needs_reconciliation fails listing blocking gate with zero mutation.
			if _, err := h.CloseMonth(ctx, CloseMonthRequest{
				Month:           "2026-06",
				AsOf:            "2026-07-02",
				QuoteMaxAgeDays: &maxAge7,
			}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("CloseMonth(needs_reconciliation) err = %v, want ErrInvalidInput", err)
			} else if !strings.Contains(err.Error(), MonthlyCloseGateQuoteFreshness) {
				t.Fatalf("CloseMonth(needs_reconciliation) err = %q, want gate code %q", err.Error(), MonthlyCloseGateQuoteFreshness)
			}
			if cur, revs := countMonthlyCloseRows(t, h); cur != 0 || revs != 0 {
				t.Fatalf("CloseMonth(needs_reconciliation) mutated store: cur=%d revs=%d", cur, revs)
			}

			// Step 3: Adjacent boundary (+1 day): quote dated 2026-06-23 -> 7d <= 7d -> "ready".
			saveTestQuote(t, h, "VTI", "281.00", "2026-06-23T20:00:00Z")
			readyRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month:           "2026-06",
				AsOf:            "2026-07-02",
				QuoteMaxAgeDays: &maxAge7,
				SweepAccountID:  "brok-1",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(7d fresh): %v", err)
			}
			assertCanonicalGateOrder(t, readyRes.Gates)
			if readyRes.Status != MonthlyCloseStatusReady || !readyRes.CanClose {
				t.Fatalf("status=%q canClose=%v, want ready/true (blockers=%v)", readyRes.Status, readyRes.CanClose, readyRes.Blockers)
			}
			if len(readyRes.Blockers) != 0 {
				t.Fatalf("blockers = %v, want empty", readyRes.Blockers)
			}
			if readyRes.SweepSummary == nil {
				t.Fatalf("expected non-nil sweepSummary")
			}
			if readyRes.MandateSummary == nil {
				t.Fatalf("expected non-nil mandateSummary")
			}
			if readyRes.ReviewSummary == nil || readyRes.ReviewSummary.Scenario != "default" {
				t.Fatalf("reviewSummary = %+v, want scenario default", readyRes.ReviewSummary)
			}
			// BalanceSheet exact-cent check: $9,700.00 cash + $50,000.00 brokerage = $59,700.00.
			if !readyRes.BalanceSheet.Complete || readyRes.BalanceSheet.KnownNetWorth.Cents() != 5970000 {
				t.Fatalf("balanceSheet = (complete=%v, knownNetWorth=%s), want (true, $59,700.00)", readyRes.BalanceSheet.Complete, readyRes.BalanceSheet.KnownNetWorth)
			}

			// Step 4: Month-end quote (2026-06-30) closed later on asOf = 2026-07-15 -> STILL "ready" (daysBetween = 0 <= 7).
			saveTestQuote(t, h, "VTI", "285.25", "2026-06-30T20:00:00Z")
			midJulyRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month:           "2026-06",
				AsOf:            "2026-07-15",
				QuoteMaxAgeDays: &maxAge7,
				SweepAccountID:  "brok-1",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(mid-July): %v", err)
			}
			if midJulyRes.Status != MonthlyCloseStatusReady || !midJulyRes.CanClose {
				t.Fatalf("mid-July status=%q canClose=%v, want ready/true", midJulyRes.Status, midJulyRes.CanClose)
			}

			// Step 5: Atomic CloseMonth persists revision 1 with provenance and passes storage verification.
			closedEnv, err := h.CloseMonth(ctx, CloseMonthRequest{
				Month:           "2026-06",
				AsOf:            "2026-07-15",
				QuoteMaxAgeDays: &maxAge7,
				SweepAccountID:  "brok-1",
				Notes:           "  June 2026 books locked cleanly.  ",
				ActorEntityID:   "person-alex",
				SourceDocID:     "doc-june-close-2026",
				ProposalID:      "prop-close-2026-06",
			})
			if err != nil {
				t.Fatalf("CloseMonth: %v", err)
			}
			if closedEnv.SchemaVersion != MonthlyCloseSchemaVersion || closedEnv.Revision != "1" || closedEnv.Status != EnvelopeStatusActive {
				t.Fatalf("unexpected envelope header: %+v", closedEnv)
			}
			if closedEnv.EffectiveAt != "2026-06-30" {
				t.Fatalf("effectiveAt = %q, want 2026-06-30", closedEnv.EffectiveAt)
			}
			if closedEnv.ActorEntityID != "person-alex" || closedEnv.SourceDocID != "doc-june-close-2026" || closedEnv.ProposalID != "prop-close-2026-06" {
				t.Fatalf("unexpected provenance: actor=%q doc=%q proposal=%q", closedEnv.ActorEntityID, closedEnv.SourceDocID, closedEnv.ProposalID)
			}
			if closedEnv.Payload.Notes != "June 2026 books locked cleanly." {
				t.Fatalf("notes = %q, want trimmed notes", closedEnv.Payload.Notes)
			}
			if len(closedEnv.Payload.DomainDigests) != 21 {
				t.Fatalf("len(domainDigests) = %d, want 21", len(closedEnv.Payload.DomainDigests))
			}
			if cur, revs := countMonthlyCloseRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("after CloseMonth rows = (%d, %d), want (1, 1)", cur, revs)
			}

			// Verify full store integrity via Verify().
			ver, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if !ver.Valid {
				t.Fatalf("Verify failed: %+v", ver.Issues)
			}

			// Subsequent MonthlyCloseStatus returns status = "closed", changedSinceClose = false.
			closedStatus, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month: "2026-06",
				AsOf:  "2026-07-15",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(closed): %v", err)
			}
			if closedStatus.Status != MonthlyCloseStatusClosed || closedStatus.CanClose {
				t.Fatalf("closedStatus = (%q, canClose=%v), want (closed, false)", closedStatus.Status, closedStatus.CanClose)
			}
			if closedStatus.ClosedRecord == nil {
				t.Fatalf("closedStatus.ClosedRecord is nil")
			}
			if closedStatus.ChangedSinceClose || len(closedStatus.ChangedDomainsSinceClose) != 0 {
				t.Fatalf("unexpected drift right after close: changed=%v domains=%v", closedStatus.ChangedSinceClose, closedStatus.ChangedDomainsSinceClose)
			}
			if !slices.Equal(closedStatus.RecentClosedMonths, []string{"2026-06"}) {
				t.Fatalf("recentClosedMonths = %v, want [2026-06]", closedStatus.RecentClosedMonths)
			}
			// Strict JSON round-trip check on MonthlyCloseStatusResult.
			rawStatus, err := json.Marshal(closedStatus)
			if err != nil {
				t.Fatalf("json.Marshal(closedStatus): %v", err)
			}
			var decodedStatus MonthlyCloseStatusResult
			if err := json.Unmarshal(rawStatus, &decodedStatus); err != nil {
				t.Fatalf("json.Unmarshal(closedStatus): %v", err)
			}
			closedBytesBefore, err := json.Marshal(closedStatus.ClosedRecord)
			if err != nil {
				t.Fatalf("json.Marshal(closedRecord before): %v", err)
			}

			// Duplicate CloseMonth fails with ErrAlreadyExists and leaves zero mutation.
			if _, err := h.CloseMonth(ctx, CloseMonthRequest{
				Month: "2026-06",
				AsOf:  "2026-07-15",
			}); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("repeat CloseMonth err = %v, want ErrAlreadyExists", err)
			}
			if cur, revs := countMonthlyCloseRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("repeat CloseMonth mutated rows = (%d, %d), want (1, 1)", cur, revs)
			}

			// State precedence check: even if queried with asOf < monthEnd, closed > open.
			precStatus, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month: "2026-06",
				AsOf:  "2026-06-15",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(closed precedence): %v", err)
			}
			if precStatus.Status != MonthlyCloseStatusClosed {
				t.Fatalf("status = %q when closed & asOf < monthEnd, want closed", precStatus.Status)
			}

			// Post-close July bank posting flips changedSinceClose = true with
			// changedDomainsSinceClose = ["bank"] while closedRecord remains byte-identical.
			if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
				ID:          "jul-coffee",
				Destination: "checking-1",
				Date:        "2026-07-05",
				Amount:      USDFromCents(-1250),
				Payee:       "Cafe",
				Category:    "dining",
			}); err != nil {
				t.Fatalf("SaveManualPosting(July bank edit): %v", err)
			}
			driftStatus, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month: "2026-06",
				AsOf:  "2026-07-16",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(post-close drift): %v", err)
			}
			if driftStatus.Status != MonthlyCloseStatusClosed {
				t.Fatalf("driftStatus.Status = %q, want closed", driftStatus.Status)
			}
			if !driftStatus.ChangedSinceClose {
				t.Fatalf("driftStatus.ChangedSinceClose = false, want true")
			}
			if !slices.Equal(driftStatus.ChangedDomainsSinceClose, []string{"bank"}) {
				t.Fatalf("changedDomainsSinceClose = %v, want [bank]", driftStatus.ChangedDomainsSinceClose)
			}
			if driftStatus.CurrentSnapshotDigest == driftStatus.ClosedRecord.Payload.SnapshotDigest {
				t.Fatalf("expected live currentSnapshotDigest to differ from closedRecord.Payload.SnapshotDigest after July bank edit")
			}
			closedBytesAfter, err := json.Marshal(driftStatus.ClosedRecord)
			if err != nil {
				t.Fatalf("json.Marshal(closedRecord after): %v", err)
			}
			if !bytes.Equal(closedBytesBefore, closedBytesAfter) {
				t.Fatalf("closedRecord mutated after post-close bank posting:\nbefore: %s\nafter:  %s", closedBytesBefore, closedBytesAfter)
			}
			if driftStatus.ClosedRecord.Payload.BalanceSheet.KnownNetWorth.Cents() != 5970000 {
				t.Fatalf("closedRecord knownNetWorth = %s, want $59,700.00", driftStatus.ClosedRecord.Payload.BalanceSheet.KnownNetWorth)
			}
		})
	}
}

// TestMonthlyClose_ZeroBudgetCloseAndNotApplicableGates verifies that a minimal
// household with known $0.00 Budget close and no bank/card/security/mandate
// records marks the 5 inapplicable gates as not_applicable and closes cleanly.
func TestMonthlyClose_ZeroBudgetCloseAndNotApplicableGates(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Opening cash $0.00 and ReconcileMonth with known $0.00.
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(0), ""); err != nil {
		t.Fatalf("SetOpeningCash($0.00): %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(0), ""); err != nil {
		t.Fatalf("ReconcileMonth($0.00): %v", err)
	}

	res, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month: "2026-06",
		AsOf:  "2026-06-30",
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus: %v", err)
	}
	assertCanonicalGateOrder(t, res.Gates)
	if res.Status != MonthlyCloseStatusReady || !res.CanClose {
		t.Fatalf("status=%q canClose=%v, want ready/true", res.Status, res.CanClose)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateBudgetClose); g.Status != MonthlyCloseGateStatusPass {
		t.Fatalf("budget_close = %+v, want pass for known $0.00 close", g)
	}
	for _, code := range []string{
		MonthlyCloseGateBankReconciliation,
		MonthlyCloseGateCardStatements,
		MonthlyCloseGateQuoteFreshness,
		MonthlyCloseGateSweepReview,
		MonthlyCloseGateMandateCompliance,
	} {
		if g := findMonthlyCloseGate(t, res.Gates, code); g.Status != MonthlyCloseGateStatusNotApplicable {
			t.Fatalf("gate %s = %+v, want not_applicable", code, g)
		}
	}
	if res.SweepSummary != nil || res.MandateSummary != nil || res.ReviewSummary != nil {
		t.Fatalf("expected nil optional summaries on minimal household")
	}
	if !res.BalanceSheet.Complete || res.BalanceSheet.KnownNetWorth.Cents() != 0 {
		t.Fatalf("balanceSheet = (complete=%v, knownNetWorth=%s), want (true, $0.00)", res.BalanceSheet.Complete, res.BalanceSheet.KnownNetWorth)
	}

	closed, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month: "2026-06",
		AsOf:  "2026-06-30",
	})
	if err != nil {
		t.Fatalf("CloseMonth($0.00): %v", err)
	}
	if closed.Payload.BalanceSheet.KnownNetWorth.Cents() != 0 {
		t.Fatalf("closed knownNetWorth = %s, want $0.00", closed.Payload.BalanceSheet.KnownNetWorth)
	}
}

// TestMonthlyClose_BankMidMonthCoverageDriftAndCardRegister exercises Gate 2
// and Gate 3 boundaries: mid-month reconciliation with/without trailing
// postings, post-reconciliation correction drift, and credit-card bank register
// reconciliation.
func TestMonthlyClose_BankMidMonthCoverageDriftAndCardRegister(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(100000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(90000), ""); err != nil {
		t.Fatalf("ReconcileMonth: %v", err)
	}
	p1, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "chk-1",
		Destination: "checking-1",
		Date:        "2026-06-10",
		Amount:      USDFromCents(-10000),
		Payee:       "Utility",
		Category:    "utilities",
	})
	if err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}

	// Reconcile checking-1 on 2026-06-20 (inside month, no postings in (2026-06-20, 2026-06-30]) -> PASS.
	closeBal := USDFromCents(90000)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking-1",
		Date:        "2026-06-20",
		Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(100000)},
		BankClose:   &closeBal,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation(mid-month): %v", err)
	}
	res, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-06", AsOf: "2026-07-01"})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(mid-month clean): %v", err)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateBankReconciliation); g.Status != MonthlyCloseGateStatusPass {
		t.Fatalf("bank_reconciliation (mid-month clean) = %+v, want pass", g)
	}

	// Add a posting on 2026-06-25 -> mid-month receipt no longer covers through 2026-06-30 -> FAIL.
	if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
		ID:          "chk-2",
		Destination: "checking-1",
		Date:        "2026-06-25",
		Amount:      USDFromCents(-5000),
		Payee:       "Grocer",
		Category:    "groceries",
	}); err != nil {
		t.Fatalf("SaveManualPosting(trailing): %v", err)
	}
	res, err = h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-06", AsOf: "2026-07-01"})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(trailing posting): %v", err)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateBankReconciliation); g.Status != MonthlyCloseGateStatusFail {
		t.Fatalf("bank_reconciliation (trailing posting) = %+v, want fail", g)
	}

	// Reconcile through 2026-06-30 -> PASS again.
	closeBal2 := USDFromCents(85000)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking-1",
		Date:        "2026-06-30",
		BankClose:   &closeBal2,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation(2026-06-30): %v", err)
	}
	res, err = h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-06", AsOf: "2026-07-01"})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(reconciled 2026-06-30): %v", err)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateBankReconciliation); g.Status != MonthlyCloseGateStatusPass {
		t.Fatalf("bank_reconciliation (reconciled) = %+v, want pass", g)
	}

	// Voiding a previously cleared posting creates non-zero CurrentDifference drift -> FAIL.
	if _, err := h.VoidManualPosting(ctx, VoidManualPostingRequest{
		ID:          "chk-1",
		Destination: "checking-1",
		Revision:    p1.Revision,
	}); err != nil {
		t.Fatalf("VoidManualPosting(drift): %v", err)
	}
	res, err = h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-06", AsOf: "2026-07-01"})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(post-close drift): %v", err)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateBankReconciliation); g.Status != MonthlyCloseGateStatusFail {
		t.Fatalf("bank_reconciliation (drift) = %+v, want fail", g)
	}

	// Credit-card bank register via OFX import without reconciliation fails Gate 3 (card_statements).
	ofx := testCardOFX("cc-acct-1", "20260601", "20260630", "-125.00", "20260630",
		testOFXTrn("DEBIT", "20260612", "-125.00", "cc-fit-1", "Online Store"),
	)
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "cc-bank",
		AccountID:   "cc-acct-1",
		Destination: "visa-1",
		Statement:   ofx,
	}); err != nil {
		t.Fatalf("ImportBankStatement(card): %v", err)
	}
	res, err = h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-06", AsOf: "2026-07-01"})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(unreconciled card register): %v", err)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateCardStatements); g.Status != MonthlyCloseGateStatusFail {
		t.Fatalf("card_statements (unreconciled card register) = %+v, want fail", g)
	}

	// Reconciling the credit-card bank register through 2026-06-30 passes Gate 3.
	ccClose := USDFromCents(-12500)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "visa-1",
		Date:        "2026-06-30",
		Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(0)},
		BankClose:   &ccClose,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation(visa-1): %v", err)
	}
	res, err = h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-06", AsOf: "2026-07-01"})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(reconciled card register): %v", err)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateCardStatements); g.Status != MonthlyCloseGateStatusPass {
		t.Fatalf("card_statements (reconciled card register) = %+v, want pass", g)
	}
}

// TestMonthlyClose_QuoteFreshnessEdgeCases verifies cash-holding exclusion,
// future quote exclusion (> asOf), quoteMaxAgeDays = 0 boundary, and scenario
// individualHoldings symbol inclusion.
func TestMonthlyClose_QuoteFreshnessEdgeCases(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(500000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(500000), ""); err != nil {
		t.Fatalf("ReconcileMonth: %v", err)
	}

	// Account holding ONLY a cash money-market fund with a symbol ("MFXX") -> not_applicable.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-cash",
			Name:        "Sweep Cash",
			Owners:      []string{"alex"},
			Institution: "Fidelity",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     KnownBalance(USDFromCents(200000)),
			Holdings: []InvestmentHolding{
				{
					Name:       "Money Market",
					Symbol:     "MFXX",
					Value:      USDFromCents(200000),
					AssetClass: RebalancingHoldingsAssetClassKindCash,
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(cash): %v", err)
	}

	res, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-06", AsOf: "2026-07-02"})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(cash holding): %v", err)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateQuoteFreshness); g.Status != MonthlyCloseGateStatusNotApplicable {
		t.Fatalf("quote_freshness for cash-only symbol = %+v, want not_applicable", g)
	}

	// Add scenario holding ticker "SYNTH" -> quote_freshness requires SYNTH.
	plan := loadDeadlineSamplePlan(t)
	plan.Stocks.IndividualHoldings = []Holding{{Ticker: "SYNTH", Shares: 10}}
	if _, err := h.CreateScenario(ctx, "equity-plan", plan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}

	// Quote dated 2026-07-05 is AFTER asOf 2026-07-02 -> fails.
	saveTestQuote(t, h, "SYNTH", "100.00", "2026-07-05T20:00:00Z")
	res, err = h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:    "2026-06",
		AsOf:     "2026-07-02",
		Scenario: "equity-plan",
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(future quote): %v", err)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateQuoteFreshness); g.Status != MonthlyCloseGateStatusFail {
		t.Fatalf("quote_freshness with only future quote = %+v, want fail", g)
	}

	// Quote dated 2026-06-29 with quoteMaxAgeDays = 0 -> fails (1d > 0d).
	h2, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore(h2): %v", err)
	}
	defer h2.Close()
	if _, err := h2.SetOpeningCash(ctx, "2026-06-01", USDFromCents(500000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h2.ReconcileMonth(ctx, "2026-06", USDFromCents(500000), ""); err != nil {
		t.Fatalf("ReconcileMonth: %v", err)
	}
	if _, err := h2.CreateScenario(ctx, "equity-plan", plan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}
	saveTestQuote(t, h2, "SYNTH", "99.00", "2026-06-29T20:00:00Z")
	maxAge0 := 0
	res, err = h2.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:           "2026-06",
		AsOf:            "2026-07-02",
		QuoteMaxAgeDays: &maxAge0,
		Scenario:        "equity-plan",
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(maxAge=0 stale): %v", err)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateQuoteFreshness); g.Status != MonthlyCloseGateStatusFail {
		t.Fatalf("quote_freshness (maxAge=0, 2026-06-29) = %+v, want fail", g)
	}

	// Quote dated 2026-06-30 with quoteMaxAgeDays = 0 -> passes (0d <= 0d).
	saveTestQuote(t, h2, "SYNTH", "101.00", "2026-06-30T20:00:00Z")
	res, err = h2.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:           "2026-06",
		AsOf:            "2026-07-02",
		QuoteMaxAgeDays: &maxAge0,
		Scenario:        "equity-plan",
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(maxAge=0 fresh): %v", err)
	}
	if g := findMonthlyCloseGate(t, res.Gates, MonthlyCloseGateQuoteFreshness); g.Status != MonthlyCloseGateStatusPass {
		t.Fatalf("quote_freshness (maxAge=0, 2026-06-30) = %+v, want pass", g)
	}
}

// TestMonthlyClose_ProvenanceValidationAndMultiMonthOrder verifies C0
// actorEntityId/sourceDocId validation (missing and archived records fail with
// zero mutation), descending recentClosedMonths ordering, and zero cross-month
// self-drift when closing a later month.
func TestMonthlyClose_ProvenanceValidationAndMultiMonthOrder(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(100000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(100000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(100000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-06): %v", err)
	}

	// Unknown actorEntityId fails at /actorEntityId with zero mutation.
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month:         "2026-05",
		AsOf:          "2026-06-01",
		ActorEntityID: "missing-actor",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown actorEntityId err = %v, want ErrInvalidInput", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/actorEntityId" {
		t.Fatalf("unknown actorEntityId pointer = (%q, %v), want /actorEntityId", ptr, ok)
	}
	if cur, revs := countMonthlyCloseRows(t, h); cur != 0 || revs != 0 {
		t.Fatalf("invalid actorEntityId mutated rows: cur=%d revs=%d", cur, revs)
	}

	// Unknown sourceDocId fails at /sourceDocId with zero mutation.
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month:       "2026-05",
		AsOf:        "2026-06-01",
		SourceDocID: "missing-doc",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown sourceDocId err = %v, want ErrInvalidInput", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/sourceDocId" {
		t.Fatalf("unknown sourceDocId pointer = (%q, %v), want /sourceDocId", ptr, ok)
	}
	if cur, revs := countMonthlyCloseRows(t, h); cur != 0 || revs != 0 {
		t.Fatalf("invalid sourceDocId mutated rows: cur=%d revs=%d", cur, revs)
	}

	// Archived actorEntityId also fails at /actorEntityId.
	ent, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		Payload:     HouseholdEntity{ID: "archived-actor", Kind: HouseholdEntityPerson, DisplayName: "Archived"},
		EffectiveAt: "2026-01-01",
	})
	if err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.ArchiveHouseholdEntity(ctx, ArchiveHouseholdEntityRequest{
		ID:               "archived-actor",
		EffectiveAt:      "2026-02-01",
		ExpectedRevision: ent.Revision,
	}); err != nil {
		t.Fatalf("ArchiveHouseholdEntity: %v", err)
	}
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month:         "2026-05",
		AsOf:          "2026-06-01",
		ActorEntityID: "archived-actor",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("archived actorEntityId err = %v, want ErrInvalidInput", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/actorEntityId" {
		t.Fatalf("archived actorEntityId pointer = (%q, %v), want /actorEntityId", ptr, ok)
	}

	// Explicit unknown scenario fails with ErrScenarioNotFound at /scenario.
	if _, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:    "2026-05",
		AsOf:     "2026-06-01",
		Scenario: "no-such-scenario",
	}); !errors.Is(err, ErrScenarioNotFound) {
		t.Fatalf("unknown scenario err = %v, want ErrScenarioNotFound", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/scenario" {
		t.Fatalf("unknown scenario pointer = (%q, %v), want /scenario", ptr, ok)
	}

	// Close 2026-05 then 2026-06; recentClosedMonths must be sorted descending and
	// closing 2026-06 must NOT cause spurious drift on 2026-05.
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{Month: "2026-05", AsOf: "2026-06-01"}); err != nil {
		t.Fatalf("CloseMonth(2026-05): %v", err)
	}
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{Month: "2026-06", AsOf: "2026-07-01"}); err != nil {
		t.Fatalf("CloseMonth(2026-06): %v", err)
	}
	mayStatus, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-05", AsOf: "2026-07-02"})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(2026-05 after 2026-06 close): %v", err)
	}
	if !slices.Equal(mayStatus.RecentClosedMonths, []string{"2026-06", "2026-05"}) {
		t.Fatalf("recentClosedMonths = %v, want [2026-06, 2026-05]", mayStatus.RecentClosedMonths)
	}
	if mayStatus.ChangedSinceClose || len(mayStatus.ChangedDomainsSinceClose) != 0 {
		t.Fatalf("closing 2026-06 triggered spurious drift on 2026-05: changed=%v domains=%v", mayStatus.ChangedSinceClose, mayStatus.ChangedDomainsSinceClose)
	}
}

// TestMonthlyClose_ConcurrentCloseMonthAtomic verifies that concurrent
// CloseMonth calls on a ready month produce exactly one revision-1 winner and
// ErrAlreadyExists for all other callers under -race.
func TestMonthlyClose_ConcurrentCloseMonthAtomic(t *testing.T) {
	ctx := context.Background()
	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(250000), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(250000), ""); err != nil {
				t.Fatalf("ReconcileMonth: %v", err)
			}

			const workers = 6
			var wg sync.WaitGroup
			start := make(chan struct{})
			errs := make([]error, workers)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-start
					_, errs[idx] = h.CloseMonth(ctx, CloseMonthRequest{
						Month: "2026-06",
						AsOf:  "2026-07-01",
					})
				}(i)
			}
			close(start)
			wg.Wait()

			wins := 0
			alreadyExists := 0
			for i, err := range errs {
				switch {
				case err == nil:
					wins++
				case errors.Is(err, ErrAlreadyExists):
					alreadyExists++
				default:
					t.Fatalf("worker %d unexpected err: %v", i, err)
				}
			}
			if wins != 1 || alreadyExists != workers-1 {
				t.Fatalf("concurrent CloseMonth wins=%d alreadyExists=%d, want 1 and %d", wins, alreadyExists, workers-1)
			}
			if cur, revs := countMonthlyCloseRows(t, h); cur != 1 || revs != 1 {
				t.Fatalf("after concurrent CloseMonth rows = (%d, %d), want (1, 1)", cur, revs)
			}
			ver, err := h.Verify(ctx)
			if err != nil || !ver.Valid {
				t.Fatalf("Verify after concurrent CloseMonth: valid=%v err=%v issues=%+v", ver.Valid, err, ver.Issues)
			}
		})
	}
}

// TestMonthEndSweepReview_BehaviorPreserved verifies that extracting
// monthEndSweepReviewTx preserves MonthEndSweepReview validation, mandate
// reserveFloor hydration, and ready/provisional calculation behavior.
func TestMonthEndSweepReview_BehaviorPreserved(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Invalid month rejected before opening transaction.
	share100 := 10000
	if _, err := h.MonthEndSweepReview(ctx, MonthEndSweepReviewRequest{
		Month:       "2026-13",
		ThroughDate: "2026-07-31",
		ShareBps:    &share100,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid month err = %v, want ErrInvalidInput", err)
	}

	if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(1200000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(1200000), ""); err != nil {
		t.Fatalf("ReconcileMonth: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-sweep",
			Name:        "Taxable Sweep",
			Owners:      []string{"alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     KnownBalance(USDFromCents(1000000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload: HouseholdMandate{
			CashReserveFloor:    USDFromCents(500000),
			CashReserveTarget:   USDFromCents(800000),
			MonthlyInvestTarget: USDFromCents(0),
			MaxSingleStockBps:   2000,
			AlertMaterialityUSD: USDFromCents(10000),
			TaxPriorityOrder:    []string{"401k_match", "hsa", "taxable_brokerage"},
			AllocationTargets:   []MandateAllocationTarget{{AssetClass: "us_equity", TargetBps: 10000, BandBps: 500}},
		},
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	res, err := h.MonthEndSweepReview(ctx, MonthEndSweepReviewRequest{
		Month:       "2026-06",
		ThroughDate: "2026-07-31",
		AccountID:   "brok-sweep",
		ShareBps:    &share100,
	})
	if err != nil {
		t.Fatalf("MonthEndSweepReview: %v", err)
	}
	if res.Readiness != "ready" {
		t.Fatalf("readiness = %q, want ready (missing=%v)", res.Readiness, res.MissingInputs)
	}
	if res.MandateApplied == nil || !slices.Equal(res.MandateApplied.HydratedFields, []string{"reserveFloor"}) {
		t.Fatalf("mandateApplied = %+v, want hydrated reserveFloor", res.MandateApplied)
	}
	if res.Breakdown == nil || res.Breakdown.ProposedTransfer.Cents() != 700000 {
		t.Fatalf("breakdown = %+v, want proposedTransfer $7,000.00", res.Breakdown)
	}
}

// TestMonthlyClose_NonBlockingWarnGatesCardTransitionAndRealEstate verifies:
//   - an unentered saved card statement blocks Gate 3 (card_statements),
//   - non-blocking warn gates (provisional sweep_review without destination
//     account and breached mandate_compliance) do not block ready/CloseMonth,
//   - realEstateMarketValues passthrough (missing valuation keeps balanceSheet
//     incomplete without purchase-price substitution; explicit market value
//     completes exact-cent net worth; unknown property ID fails at
//     /realEstateMarketValues/<id>).
func TestMonthlyClose_NonBlockingWarnGatesCardTransitionAndRealEstate(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	// Opening cash $2,000.00 and reconciled 2026-06 Budget close ($2,000.00).
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(200000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(200000), ""); err != nil {
		t.Fatalf("ReconcileMonth: %v", err)
	}

	// Saved card closing 2026-06-25 (payment month 2026-07), initially unentered.
	if _, err := h.SaveCard(ctx, SaveCardRequest{
		ID:         "card-main",
		Name:       "Main Card",
		ClosingDay: 25,
		PaymentDay: 20,
	}); err != nil {
		t.Fatalf("SaveCard: %v", err)
	}

	// Active HouseholdMandate with CashReserveFloor ($10,000.00) > cash ($2,000.00)
	// so mandate_compliance breaches (warn, non-blocking) and sweep_review runs
	// without SweepAccountID (provisional -> warn, non-blocking).
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		Payload: HouseholdMandate{
			CashReserveFloor:    USDFromCents(1000000),
			CashReserveTarget:   USDFromCents(1500000),
			MonthlyInvestTarget: USDFromCents(0),
			MaxSingleStockBps:   2000,
			AlertMaterialityUSD: USDFromCents(10000),
			TaxPriorityOrder:    []string{"401k_match", "taxable_brokerage"},
			AllocationTargets:   []MandateAllocationTarget{{AssetClass: "us_equity", TargetBps: 10000, BandBps: 500}},
		},
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	// Active real estate property with purchase price $350,000.00 (never substituted).
	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID:                        "home-1",
			Name:                      "Primary Home",
			Kind:                      "primary_residence",
			Owner:                     "household",
			PurchaseDate:              "2020-01-15",
			PurchasePrice:             USDFromCents(35000000),
			PrimaryResidenceStartDate: "2020-01-15",
			PrimaryResidenceEndDate:   "2026-12-31",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	// Unknown property ID in realEstateMarketValues fails at /realEstateMarketValues/no-such-home.
	if _, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:                  "2026-06",
		AsOf:                   "2026-07-02",
		RealEstateMarketValues: map[string]USD{"no-such-home": USDFromCents(10000000)},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown property err = %v, want ErrInvalidInput", err)
	} else if ptr, ok := InputPointer(err); !ok || ptr != "/realEstateMarketValues/no-such-home" {
		t.Fatalf("unknown property pointer = (%q, %v), want /realEstateMarketValues/no-such-home", ptr, ok)
	}

	// Unentered card statement blocks Gate 3 (needs_reconciliation); missing
	// property valuation leaves balanceSheet incomplete (knownNetWorth = $2,000.00,
	// never substituting $350,000.00 purchase price).
	blockedRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month: "2026-06",
		AsOf:  "2026-07-02",
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(unentered card): %v", err)
	}
	assertCanonicalGateOrder(t, blockedRes.Gates)
	if blockedRes.Status != MonthlyCloseStatusNeedsReconciliation || blockedRes.CanClose {
		t.Fatalf("status=%q canClose=%v, want needs_reconciliation/false", blockedRes.Status, blockedRes.CanClose)
	}
	if !slices.Equal(blockedRes.Blockers, []string{MonthlyCloseGateCardStatements}) {
		t.Fatalf("blockers = %v, want [card_statements]", blockedRes.Blockers)
	}
	if g := findMonthlyCloseGate(t, blockedRes.Gates, MonthlyCloseGateCardStatements); g.Status != MonthlyCloseGateStatusFail {
		t.Fatalf("card_statements = %+v, want fail", g)
	}
	if g := findMonthlyCloseGate(t, blockedRes.Gates, MonthlyCloseGateSweepReview); g.Status != MonthlyCloseGateStatusWarn || g.Blocking {
		t.Fatalf("sweep_review = %+v, want non-blocking warn", g)
	}
	if g := findMonthlyCloseGate(t, blockedRes.Gates, MonthlyCloseGateMandateCompliance); g.Status != MonthlyCloseGateStatusWarn || g.Blocking {
		t.Fatalf("mandate_compliance = %+v, want non-blocking warn", g)
	}
	if blockedRes.BalanceSheet.Complete {
		t.Fatalf("expected incomplete balanceSheet when home-1 has no market value")
	}
	if blockedRes.BalanceSheet.KnownNetWorth.Cents() != 200000 {
		t.Fatalf("knownNetWorth = %s, want $2,000.00 (no purchase price substitution)", blockedRes.BalanceSheet.KnownNetWorth)
	}
	if !slices.Equal(blockedRes.BalanceSheet.MissingValuationRefs, []string{"property:home-1"}) {
		t.Fatalf("missingValuationRefs = %v, want [property:home-1]", blockedRes.BalanceSheet.MissingValuationRefs)
	}

	// Enter $0.00 card statement and provide explicit home-1 market value ($400,000.00).
	// Even with both non-blocking gates in "warn", status becomes "ready" and CloseMonth succeeds.
	if _, err := h.SaveCardStatement(ctx, SaveCardStatementRequest{
		CardID:       "card-main",
		PaymentMonth: "2026-07",
		Amount:       USDFromCents(0),
	}); err != nil {
		t.Fatalf("SaveCardStatement($0.00): %v", err)
	}

	readyRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:                  "2026-06",
		AsOf:                   "2026-07-02",
		RealEstateMarketValues: map[string]USD{"home-1": USDFromCents(40000000)},
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(ready with warn gates): %v", err)
	}
	if readyRes.Status != MonthlyCloseStatusReady || !readyRes.CanClose || len(readyRes.Blockers) != 0 {
		t.Fatalf("status=%q canClose=%v blockers=%v, want ready/true/empty", readyRes.Status, readyRes.CanClose, readyRes.Blockers)
	}
	if g := findMonthlyCloseGate(t, readyRes.Gates, MonthlyCloseGateSweepReview); g.Status != MonthlyCloseGateStatusWarn {
		t.Fatalf("sweep_review = %+v, want warn", g)
	}
	if g := findMonthlyCloseGate(t, readyRes.Gates, MonthlyCloseGateMandateCompliance); g.Status != MonthlyCloseGateStatusWarn {
		t.Fatalf("mandate_compliance = %+v, want warn", g)
	}
	if !readyRes.BalanceSheet.Complete || readyRes.BalanceSheet.KnownNetWorth.Cents() != 40200000 {
		t.Fatalf("balanceSheet = (complete=%v, knownNetWorth=%s), want (true, $402,000.00)", readyRes.BalanceSheet.Complete, readyRes.BalanceSheet.KnownNetWorth)
	}

	closedEnv, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month:                  "2026-06",
		AsOf:                   "2026-07-02",
		RealEstateMarketValues: map[string]USD{"home-1": USDFromCents(40000000)},
	})
	if err != nil {
		t.Fatalf("CloseMonth(with warn gates): %v", err)
	}
	if closedEnv.Payload.BalanceSheet.KnownNetWorth.Cents() != 40200000 {
		t.Fatalf("closed knownNetWorth = %s, want $402,000.00", closedEnv.Payload.BalanceSheet.KnownNetWorth)
	}
	if closedEnv.Payload.SweepSummary == nil || closedEnv.Payload.MandateSummary == nil {
		t.Fatalf("expected persisted sweepSummary and mandateSummary, got sweep=%v mandate=%v", closedEnv.Payload.SweepSummary, closedEnv.Payload.MandateSummary)
	}
	if closedEnv.Payload.MandateSummary.OverallStatus != MandateStatusBreach {
		t.Fatalf("mandateSummary.OverallStatus = %q, want %q", closedEnv.Payload.MandateSummary.OverallStatus, MandateStatusBreach)
	}
	ver, err := h.Verify(ctx)
	if err != nil || !ver.Valid {
		t.Fatalf("Verify: valid=%v err=%v issues=%+v", ver.Valid, err, ver.Issues)
	}
}

// TestMonthlyClose_Case5_A1MetadataDriftIsolation verifies Financial Case 5
// across both memory and SQLite stores:
//   - monthlyCloseDomainDigests(state) freezes strictly the 21 canonical
//     financial domains and excludes monthlyCloses, dataSources, syncCoverages,
//     and sourceRecords.
//   - After closing 2026-06, mutating DataSources (create + rev 2 update),
//     SyncCoverages (recording July sync coverage), and SourceRecords (pending
//     July transaction via IngestNormalizedBatch) advances HouseholdState.Digest
//     and the A1 domain counts, yet NEVER flips changedSinceClose to true on the
//     already-closed 2026-06 month.
//   - A subsequent backdated bank posting immediately flips
//     changedSinceClose == true with changedDomainsSinceClose == ["bank"] while
//     closedRecord remains byte-identical.
func TestMonthlyClose_Case5_A1MetadataDriftIsolation(t *testing.T) {
	ctx := context.Background()
	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)
			seedWorkedCase1Household(t, h)

			// Satisfy all blocking gates for 2026-06 and close the month.
			saveTestQuote(t, h, "VTI", "250.00", "2026-06-30T20:00:00Z")
			checkingClose := USDFromCents(970000)
			if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
				Destination: "checking-1",
				Date:        "2026-06-30",
				Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
				BankClose:   &checkingClose,
			}); err != nil {
				t.Fatalf("FinishBankReconciliation: %v", err)
			}
			if _, err := h.SaveCardStatement(ctx, SaveCardStatementRequest{
				CardID:       "card-1",
				PaymentMonth: "2026-07",
				Amount:       USDFromCents(0),
			}); err != nil {
				t.Fatalf("SaveCardStatement: %v", err)
			}
			if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(970000), ""); err != nil {
				t.Fatalf("ReconcileMonth(2026-06): %v", err)
			}

			closedEnv, err := h.CloseMonth(ctx, CloseMonthRequest{
				Month:         "2026-06",
				AsOf:          "2026-07-02",
				ActorEntityID: "person-alex",
				SourceDocID:   "doc-june-close-2026",
			})
			if err != nil {
				t.Fatalf("CloseMonth(2026-06): %v", err)
			}
			if len(closedEnv.Payload.DomainDigests) != 21 {
				t.Fatalf("len(closedEnv.Payload.DomainDigests) = %d, want 21", len(closedEnv.Payload.DomainDigests))
			}
			for _, excluded := range []string{"monthlyCloses", "dataSources", "syncCoverages", "sourceRecords"} {
				if _, ok := closedEnv.Payload.DomainDigests[excluded]; ok {
					t.Fatalf("closedEnv.Payload.DomainDigests unexpectedly contains %q", excluded)
				}
			}

			closedBytesBefore, err := json.Marshal(closedEnv)
			if err != nil {
				t.Fatalf("json.Marshal(closedEnv): %v", err)
			}
			stateAtClose, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(at close): %v", err)
			}

			assertNoDrift := func(stage string) {
				t.Helper()
				st, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
					Month: "2026-06",
					AsOf:  "2026-07-16",
				})
				if err != nil {
					t.Fatalf("MonthlyCloseStatus(%s): %v", stage, err)
				}
				if st.Status != MonthlyCloseStatusClosed {
					t.Fatalf("%s: status = %q, want closed", stage, st.Status)
				}
				if st.ChangedSinceClose || len(st.ChangedDomainsSinceClose) != 0 {
					t.Fatalf("%s: unexpected post-close drift: changed=%v domains=%v", stage, st.ChangedSinceClose, st.ChangedDomainsSinceClose)
				}
				if st.CurrentSnapshotDigest != closedEnv.Payload.SnapshotDigest {
					t.Fatalf("%s: currentSnapshotDigest = %q, want %q", stage, st.CurrentSnapshotDigest, closedEnv.Payload.SnapshotDigest)
				}
			}
			assertNoDrift("immediately after close")

			// 1. SaveDataSource (rev 1 + rev 2) in July -> HouseholdState advances, closed 2026-06 has ZERO drift.
			ds1, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
				EffectiveAt: "2026-07-05",
				Payload: DataSource{
					ID:               "agg-chase",
					Name:             "Chase Aggregator",
					Kind:             DataSourceKindAggregator,
					ProviderLabel:    "simplefin",
					SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
					ValuationPolicy:  ValuationPolicyObserved,
					Bindings: []AccountSourceBinding{{
						TargetRef:         "bank:checking-1",
						ExternalAccountID: "chk-ext-1",
						BankAccountKind:   BankAccountKindDeposit,
						BankID:            "CHASE",
						SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
						DomainAuthority: map[DataSourceDomain]int{
							DataSourceDomainTransactions: 20,
							DataSourceDomainBalances:     20,
						},
					}},
				},
			})
			if err != nil {
				t.Fatalf("SaveDataSource(rev 1): %v", err)
			}
			if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
				EffectiveAt:      "2026-07-06",
				ExpectedRevision: ds1.Revision,
				Payload: DataSource{
					ID:               "agg-chase",
					Name:             "Chase Aggregator v2",
					Kind:             DataSourceKindAggregator,
					ProviderLabel:    "simplefin",
					SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
					ValuationPolicy:  ValuationPolicyObserved,
					Bindings:         ds1.Payload.Bindings,
				},
			}); err != nil {
				t.Fatalf("SaveDataSource(rev 2): %v", err)
			}
			assertNoDrift("after SaveDataSource rev 1 & rev 2")

			// 2. Record SyncCoverage in July -> HouseholdState advances, closed 2026-06 has ZERO drift.
			scTime := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
			scPayload := json.RawMessage(`{"id":"agg-chase|transactions|bank:checking-1","sourceId":"agg-chase","domain":"transactions","targetRef":"bank:checking-1","status":"no_activity","coveredFrom":"2026-07-01","coveredThrough":"2026-07-10","lastSyncedAt":"2026-07-10T12:00:00Z"}`)
			scEnv, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
				SchemaVersion: SyncCoverageSchemaVersion,
				Revision:      "1",
				Status:        storage.EnvelopeStatusActive,
				EffectiveAt:   "2026-07-10",
				RecordedAt:    scTime.Format(time.RFC3339Nano),
				Payload:       scPayload,
			})
			if err != nil {
				t.Fatalf("EncodeEnvelope(synccoverage): %v", err)
			}
			scCur, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: string(scEnv)})
			if err != nil {
				t.Fatalf("Marshal(synccoverage): %v", err)
			}
			if err := h.db.Update(ctx, func(w household.Writer) error {
				return storage.WriteDual(w, storage.DualWriteRequest{
					CurrentCollection:  syncCoverageCollection,
					RevisionCollection: syncCoverageRevisionCollection,
					EntityParts:        []string{"agg-chase|transactions|bank:checking-1"},
					CurrentValue:       scCur,
					SchemaVersion:      SyncCoverageSchemaVersion,
					Revision:           1,
					EffectiveAt:        "2026-07-10",
					RecordedAt:         scTime,
					Payload:            scPayload,
				})
			}); err != nil {
				t.Fatalf("WriteDual(synccoverage): %v", err)
			}
			assertNoDrift("after SyncCoverage write")

			// 3. Ingest a pending July bank transaction -> creates SourceRecord without mutating canonical bank register;
			// closed 2026-06 STILL has ZERO drift.
			if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
				SourceID:    "agg-chase",
				ImportedAt:  "2026-07-12T12:05:00Z",
				EffectiveAt: "2026-07-12",
				BankTransactions: []NormalizedBankTransaction{{
					ExternalRecordID: "ext-jul-pend-1",
					TargetRef:        "bank:checking-1",
					Status:           SourceRecordStatePending,
					EffectiveDate:    "2026-07-12",
					AuthorizedDate:   "2026-07-12",
					Amount:           USDFromCents(-1875),
					Payee:            "Corner Roasters",
					BankKind:         "POS",
					ObservedAt:       "2026-07-12T12:00:00Z",
				}},
			}); err != nil {
				t.Fatalf("IngestNormalizedBatch(pending): %v", err)
			}
			assertNoDrift("after pending SourceRecord ingest")

			// Confirm HouseholdState DID advance across all 3 A1 domains.
			stateAfterA1, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after A1): %v", err)
			}
			if stateAfterA1.Digest == stateAtClose.Digest {
				t.Fatalf("expected HouseholdState.Digest to advance after A1 writes")
			}
			if stateAfterA1.DataSources.Count != 1 || stateAfterA1.SyncCoverages.Count != 1 || stateAfterA1.SourceRecords.Count != 1 {
				t.Fatalf("unexpected A1 domain counts: ds=%d sc=%d sr=%d, want 1/1/1",
					stateAfterA1.DataSources.Count, stateAfterA1.SyncCoverages.Count, stateAfterA1.SourceRecords.Count)
			}

			// 4. Positive control: backdated bank posting in 2026-06 MUST flip changedSinceClose=true with ["bank"] ONLY.
			if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
				ID:          "jun-backdated-fee",
				Destination: "checking-1",
				Date:        "2026-06-28",
				Amount:      USDFromCents(-1500),
				Payee:       "Wire Fee",
				Category:    "fees",
			}); err != nil {
				t.Fatalf("SaveManualPosting(backdated June): %v", err)
			}
			drifted, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month: "2026-06",
				AsOf:  "2026-07-16",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(after backdated bank posting): %v", err)
			}
			if !drifted.ChangedSinceClose {
				t.Fatalf("drifted.ChangedSinceClose = false, want true after backdated June bank posting")
			}
			if !slices.Equal(drifted.ChangedDomainsSinceClose, []string{"bank"}) {
				t.Fatalf("drifted.ChangedDomainsSinceClose = %v, want [bank]", drifted.ChangedDomainsSinceClose)
			}
			closedBytesAfter, err := json.Marshal(drifted.ClosedRecord)
			if err != nil {
				t.Fatalf("json.Marshal(drifted.ClosedRecord): %v", err)
			}
			if !bytes.Equal(closedBytesBefore, closedBytesAfter) {
				t.Fatalf("closedRecord mutated after A1 writes + backdated bank posting")
			}
		})
	}
}

// TestMonthlyClose_Case5_C10PlanningDriftIsolation verifies that C10 forward
// planning domains (householdGoals, householdLifeEvents, baselinePlans) are
// excluded from MonthlyClose's 21 canonical historical financial domains:
//   - Writing, updating, and tombstoning records in v1/householdgoal,
//     v1/householdlifeevent, and v1/baselineplan advances HouseholdState.Digest
//     without ever flipping changedSinceClose on an already-closed 2026-06 month.
//   - A subsequent backdated June bank posting immediately flips
//     changedSinceClose == true with changedDomainsSinceClose == ["bank"] while
//     closedRecord remains byte-identical.
func TestMonthlyClose_Case5_C10PlanningDriftIsolation(t *testing.T) {
	ctx := context.Background()
	t1 := time.Date(2026, 7, 5, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 6, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 7, 12, 0, 0, 0, time.UTC)

	writeC10 := func(t *testing.T, h *Household, curCol, revCol, key string, rev int64, effectiveAt string, recordedAt time.Time, payload string) {
		t.Helper()
		rawPayload := json.RawMessage(payload)
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 1,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   effectiveAt,
			RecordedAt:    recordedAt.UTC().Format(time.RFC3339Nano),
			Payload:       rawPayload,
		})
		if err != nil {
			t.Fatalf("EncodeEnvelope(%s): %v", curCol, err)
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			t.Fatalf("Marshal(%s): %v", curCol, err)
		}
		if err := h.db.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  curCol,
				RevisionCollection: revCol,
				EntityParts:        []string{key},
				CurrentValue:       curBytes,
				SchemaVersion:      1,
				Revision:           rev,
				EffectiveAt:        effectiveAt,
				RecordedAt:         recordedAt,
				Payload:            rawPayload,
			})
		}); err != nil {
			t.Fatalf("WriteDual(%s rev %d): %v", curCol, rev, err)
		}
	}

	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)
			seedWorkedCase1Household(t, h)

			// Satisfy all blocking gates for 2026-06 and close the month.
			saveTestQuote(t, h, "VTI", "250.00", "2026-06-30T20:00:00Z")
			checkingClose := USDFromCents(970000)
			if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
				Destination: "checking-1",
				Date:        "2026-06-30",
				Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
				BankClose:   &checkingClose,
			}); err != nil {
				t.Fatalf("FinishBankReconciliation: %v", err)
			}
			if _, err := h.SaveCardStatement(ctx, SaveCardStatementRequest{
				CardID:       "card-1",
				PaymentMonth: "2026-07",
				Amount:       USDFromCents(0),
			}); err != nil {
				t.Fatalf("SaveCardStatement: %v", err)
			}
			if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(970000), ""); err != nil {
				t.Fatalf("ReconcileMonth(2026-06): %v", err)
			}

			closedEnv, err := h.CloseMonth(ctx, CloseMonthRequest{
				Month:         "2026-06",
				AsOf:          "2026-07-02",
				ActorEntityID: "person-alex",
				SourceDocID:   "doc-june-close-2026",
			})
			if err != nil {
				t.Fatalf("CloseMonth(2026-06): %v", err)
			}
			if len(closedEnv.Payload.DomainDigests) != 21 {
				t.Fatalf("len(closedEnv.Payload.DomainDigests) = %d, want 21", len(closedEnv.Payload.DomainDigests))
			}
			for _, excluded := range []string{"monthlyCloses", "dataSources", "syncCoverages", "sourceRecords", "householdGoals", "householdLifeEvents", "baselinePlans", "taxYearPositions", "privateBusinessK1s", "evidenceRefs", "extractionIntakes"} {
				if _, ok := closedEnv.Payload.DomainDigests[excluded]; ok {
					t.Fatalf("closedEnv.Payload.DomainDigests unexpectedly contains %q", excluded)
				}
			}

			closedBytesBefore, err := json.Marshal(closedEnv)
			if err != nil {
				t.Fatalf("json.Marshal(closedEnv): %v", err)
			}
			stateAtClose, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(at close): %v", err)
			}

			assertNoDrift := func(stage string) {
				t.Helper()
				st, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
					Month: "2026-06",
					AsOf:  "2026-07-16",
				})
				if err != nil {
					t.Fatalf("MonthlyCloseStatus(%s): %v", stage, err)
				}
				if st.Status != MonthlyCloseStatusClosed {
					t.Fatalf("%s: status = %q, want closed", stage, st.Status)
				}
				if st.ChangedSinceClose || len(st.ChangedDomainsSinceClose) != 0 {
					t.Fatalf("%s: unexpected post-close drift: changed=%v domains=%v", stage, st.ChangedSinceClose, st.ChangedDomainsSinceClose)
				}
				if st.CurrentSnapshotDigest != closedEnv.Payload.SnapshotDigest {
					t.Fatalf("%s: currentSnapshotDigest = %q, want %q", stage, st.CurrentSnapshotDigest, closedEnv.Payload.SnapshotDigest)
				}
				gotClosedBytes, err := json.Marshal(st.ClosedRecord)
				if err != nil {
					t.Fatalf("%s: json.Marshal(st.ClosedRecord): %v", stage, err)
				}
				if !bytes.Equal(closedBytesBefore, gotClosedBytes) {
					t.Fatalf("%s: closedRecord mutated", stage)
				}
			}
			assertNoDrift("immediately after close")

			// Write rev 1 + rev 2 across all 3 C10 planning collections.
			writeC10(t, h, "v1/householdgoal", "v1/householdgoalrev", "goal-college", 1, "2026-07-05", t1, `{"id":"goal-college","title":"College"}`)
			writeC10(t, h, "v1/householdgoal", "v1/householdgoalrev", "goal-college", 2, "2026-07-06", t2, `{"id":"goal-college","title":"College v2"}`)
			writeC10(t, h, "v1/householdlifeevent", "v1/householdlifeeventrev", "ev-sabbatical", 1, "2026-07-05", t1, `{"id":"ev-sabbatical","title":"Sabbatical"}`)
			writeC10(t, h, "v1/householdlifeevent", "v1/householdlifeeventrev", "ev-sabbatical", 2, "2026-07-06", t2, `{"id":"ev-sabbatical","title":"Sabbatical v2"}`)
			writeC10(t, h, "v1/baselineplan", "v1/baselineplanrev", "default", 1, "2026-07-05", t1, `{"id":"default","title":"Baseline"}`)
			writeC10(t, h, "v1/baselineplan", "v1/baselineplanrev", "default", 2, "2026-07-06", t2, `{"id":"default","title":"Baseline v2"}`)

			stateAfterC10, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after C10): %v", err)
			}
			if stateAfterC10.Digest == stateAtClose.Digest {
				t.Fatalf("expected HouseholdState.Digest to advance after C10 writes")
			}
			if stateAfterC10.HouseholdGoals.Count != 1 || stateAfterC10.HouseholdLifeEvents.Count != 1 || stateAfterC10.BaselinePlans.Count != 1 {
				t.Fatalf("unexpected C10 counts: goals=%d events=%d plans=%d",
					stateAfterC10.HouseholdGoals.Count, stateAfterC10.HouseholdLifeEvents.Count, stateAfterC10.BaselinePlans.Count)
			}
			assertNoDrift("after C10 writes and updates")

			// Tombstone all 3 C10 records -> HouseholdState moves again, closed 2026-06 still has ZERO drift.
			for _, tc := range []struct {
				curCol, revCol, key string
			}{
				{"v1/householdgoal", "v1/householdgoalrev", "goal-college"},
				{"v1/householdlifeevent", "v1/householdlifeeventrev", "ev-sabbatical"},
				{"v1/baselineplan", "v1/baselineplanrev", "default"},
			} {
				if err := h.db.Update(ctx, func(w household.Writer) error {
					return storage.TombstoneDual(w, storage.DualWriteRequest{
						CurrentCollection:  tc.curCol,
						RevisionCollection: tc.revCol,
						EntityParts:        []string{tc.key},
						SchemaVersion:      1,
						Revision:           3,
						EffectiveAt:        "2026-07-07",
						RecordedAt:         t3,
					})
				}); err != nil {
					t.Fatalf("TombstoneDual(%s): %v", tc.curCol, err)
				}
			}
			assertNoDrift("after C10 tombstones")

			// Positive control: backdated bank posting in 2026-06 MUST flip changedSinceClose=true with ["bank"] ONLY.
			if _, err := h.SaveManualPosting(ctx, ManualPostingRequest{
				ID:          "jun-backdated-c10-control",
				Destination: "checking-1",
				Date:        "2026-06-28",
				Amount:      USDFromCents(-1500),
				Payee:       "Wire Fee",
				Category:    "fees",
			}); err != nil {
				t.Fatalf("SaveManualPosting(backdated June): %v", err)
			}
			drifted, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month: "2026-06",
				AsOf:  "2026-07-16",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(after backdated bank posting): %v", err)
			}
			if !drifted.ChangedSinceClose {
				t.Fatalf("drifted.ChangedSinceClose = false, want true after backdated June bank posting")
			}
			if !slices.Equal(drifted.ChangedDomainsSinceClose, []string{"bank"}) {
				t.Fatalf("drifted.ChangedDomainsSinceClose = %v, want [bank]", drifted.ChangedDomainsSinceClose)
			}
			closedBytesAfter, err := json.Marshal(drifted.ClosedRecord)
			if err != nil {
				t.Fatalf("json.Marshal(drifted.ClosedRecord): %v", err)
			}
			if !bytes.Equal(closedBytesBefore, closedBytesAfter) {
				t.Fatalf("closedRecord mutated after C10 writes + backdated bank posting")
			}
		})
	}
}

// TestMonthlyClose_C11EvidenceDriftIsolation_FinancialCase6 verifies Financial
// Case 6: C7 MonthlyClose retains strictly 21 frozen canonical financial
// domains (excluding C11 evidenceRefs and extractionIntakes). Writing,
// updating, verifying, and tombstoning C11 evidence_ref / extraction_intake
// records in 2026-07 advances HouseholdState while leaving closed 2026-06 at
// changedSinceClose=false with 0-cent drift, whereas mutating canonical
// insurance policy policy:term-20y ($1,000,000.00 -> $1,500,000.00) immediately
// flips changedSinceClose=true with changedDomainsSinceClose=["insurancePolicies"].
func TestMonthlyClose_C11EvidenceDriftIsolation_FinancialCase6(t *testing.T) {
	ctx := context.Background()
	t1 := time.Date(2026, 7, 5, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 6, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 7, 12, 0, 0, 0, time.UTC)

	writeC11 := func(t *testing.T, h *Household, curCol, revCol, key string, rev int64, effectiveAt string, recordedAt time.Time, payload string) {
		t.Helper()
		rawPayload := json.RawMessage(payload)
		envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 1,
			Revision:      strconv.FormatInt(rev, 10),
			Status:        storage.EnvelopeStatusActive,
			EffectiveAt:   effectiveAt,
			RecordedAt:    recordedAt.UTC().Format(time.RFC3339Nano),
			Payload:       rawPayload,
		})
		if err != nil {
			t.Fatalf("EncodeEnvelope(%s): %v", curCol, err)
		}
		curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
		if err != nil {
			t.Fatalf("Marshal(%s): %v", curCol, err)
		}
		if err := h.db.Update(ctx, func(w household.Writer) error {
			return storage.WriteDual(w, storage.DualWriteRequest{
				CurrentCollection:  curCol,
				RevisionCollection: revCol,
				EntityParts:        []string{key},
				CurrentValue:       curBytes,
				SchemaVersion:      1,
				Revision:           rev,
				EffectiveAt:        effectiveAt,
				RecordedAt:         recordedAt,
				Payload:            rawPayload,
			})
		}); err != nil {
			t.Fatalf("WriteDual(%s rev %d): %v", curCol, rev, err)
		}
	}

	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)
			seedWorkedCase1Household(t, h)

			// Seed active InsurancePolicy policy:term-20y ($1,000,000.00 coverage) prior to closing 2026-06.
			savedPol, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				EffectiveAt:   "2026-06-01",
				ActorEntityID: "person-alex",
				Payload: InsurancePolicy{
					ID:                "term-20y",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Pacific Mutual",
					PolicyNumber:      "TERM-2026-001",
					EmployerSponsored: false,
					InsuredEntityID:   "person-alex",
					OwnerEntityID:     "person-alex",
					CoverageAmount:    USDFromCents(1_000_000_00),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(1200_00),
					RenewalDate:       "2027-06-01",
					TermEndDate:       "2046-06-01",
				},
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy(term-20y): %v", err)
			}

			// Satisfy all blocking gates for 2026-06 and close the month.
			saveTestQuote(t, h, "VTI", "250.00", "2026-06-30T20:00:00Z")
			checkingClose := USDFromCents(970000)
			if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
				Destination: "checking-1",
				Date:        "2026-06-30",
				Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
				BankClose:   &checkingClose,
			}); err != nil {
				t.Fatalf("FinishBankReconciliation: %v", err)
			}
			if _, err := h.SaveCardStatement(ctx, SaveCardStatementRequest{
				CardID:       "card-1",
				PaymentMonth: "2026-07",
				Amount:       USDFromCents(0),
			}); err != nil {
				t.Fatalf("SaveCardStatement: %v", err)
			}
			if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(970000), ""); err != nil {
				t.Fatalf("ReconcileMonth(2026-06): %v", err)
			}

			closedEnv, err := h.CloseMonth(ctx, CloseMonthRequest{
				Month:         "2026-06",
				AsOf:          "2026-07-02",
				ActorEntityID: "person-alex",
				SourceDocID:   "doc-june-close-2026",
			})
			if err != nil {
				t.Fatalf("CloseMonth(2026-06): %v", err)
			}
			if len(closedEnv.Payload.DomainDigests) != 21 {
				t.Fatalf("len(closedEnv.Payload.DomainDigests) = %d, want 21", len(closedEnv.Payload.DomainDigests))
			}
			for _, excluded := range []string{"evidenceRefs", "extractionIntakes"} {
				if _, ok := closedEnv.Payload.DomainDigests[excluded]; ok {
					t.Fatalf("closedEnv.Payload.DomainDigests unexpectedly contains %q", excluded)
				}
			}

			closedBytesBefore, err := json.Marshal(closedEnv)
			if err != nil {
				t.Fatalf("json.Marshal(closedEnv): %v", err)
			}
			prevState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(at close): %v", err)
			}

			assertNoDrift := func(stage string) {
				t.Helper()
				st, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
					Month: "2026-06",
					AsOf:  "2026-07-16",
				})
				if err != nil {
					t.Fatalf("MonthlyCloseStatus(%s): %v", stage, err)
				}
				if st.Status != MonthlyCloseStatusClosed {
					t.Fatalf("%s: status = %q, want closed", stage, st.Status)
				}
				if st.ChangedSinceClose || len(st.ChangedDomainsSinceClose) != 0 {
					t.Fatalf("%s: unexpected post-close drift: changed=%v domains=%v", stage, st.ChangedSinceClose, st.ChangedDomainsSinceClose)
				}
				if st.CurrentSnapshotDigest != closedEnv.Payload.SnapshotDigest {
					t.Fatalf("%s: currentSnapshotDigest = %q, want %q", stage, st.CurrentSnapshotDigest, closedEnv.Payload.SnapshotDigest)
				}
				gotClosedBytes, err := json.Marshal(st.ClosedRecord)
				if err != nil {
					t.Fatalf("%s: json.Marshal(st.ClosedRecord): %v", stage, err)
				}
				if !bytes.Equal(closedBytesBefore, gotClosedBytes) {
					t.Fatalf("%s: closedRecord mutated", stage)
				}
			}
			assertNoDrift("immediately after close")

			// Step 1: Write rev 1 to v1/evidenceref and v1/extractionintake -> HouseholdState advances, closed 2026-06 has ZERO drift.
			writeC11(t, h, EvidenceRefCollection, EvidenceRefRevisionCollection, "ev-term-20y", 1, "2026-07-05", t1,
				`{"id":"ev-term-20y","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1000000.00"}},"documentRefId":"doc-june-close-2026","documentSha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","effectiveDate":"2026-06-01","observedAt":"2026-07-05T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified"}`)
			writeC11(t, h, ExtractionIntakeCollection, ExtractionIntakeRevisionCollection, "intake-term-20y", 1, "2026-07-05", t1,
				`{"id":"intake-term-20y","documentRefId":"doc-june-close-2026","documentSha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","documentProfile":"insurance_policy","extractionMethod":"ocr_extraction","extractionAgent":"local-ocr-v1","completeness":"complete","contentDigest":"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210","extractedEvidenceIds":["ev-term-20y"],"unextractedFields":[],"conflictCount":0,"warnings":[],"observedAt":"2026-07-05T12:00:00Z"}`)
			afterRev1, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if afterRev1.Digest == prevState.Digest || afterRev1.EvidenceRefs.Count != 1 || afterRev1.ExtractionIntakes.Count != 1 {
				t.Fatalf("expected HouseholdState to advance on C11 rev 1: %+v", afterRev1)
			}
			assertNoDrift("after C11 rev 1 writes")
			prevState = afterRev1

			// Step 2: Update/verify rev 2 -> HouseholdState advances again, closed 2026-06 still has ZERO drift.
			writeC11(t, h, EvidenceRefCollection, EvidenceRefRevisionCollection, "ev-term-20y", 2, "2026-07-06", t2,
				`{"id":"ev-term-20y","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1000000.00"}},"documentRefId":"doc-june-close-2026","documentSha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","effectiveDate":"2026-06-01","observedAt":"2026-07-05T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"verified_document","verificationStatus":"verified","verifiedAt":"2026-07-06T12:00:00Z","verifiedByEntityId":"person-alex"}`)
			writeC11(t, h, ExtractionIntakeCollection, ExtractionIntakeRevisionCollection, "intake-term-20y", 2, "2026-07-06", t2,
				`{"id":"intake-term-20y","documentRefId":"doc-june-close-2026","documentSha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","documentProfile":"insurance_policy","extractionMethod":"ocr_extraction","extractionAgent":"local-ocr-v1","completeness":"complete","contentDigest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","extractedEvidenceIds":["ev-term-20y"],"unextractedFields":[],"conflictCount":0,"warnings":[],"observedAt":"2026-07-06T12:00:00Z"}`)
			afterRev2, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if afterRev2.Digest == prevState.Digest || afterRev2.EvidenceRefs.Digest == prevState.EvidenceRefs.Digest || afterRev2.ExtractionIntakes.Digest == prevState.ExtractionIntakes.Digest {
				t.Fatalf("expected HouseholdState digests to advance on C11 rev 2")
			}
			assertNoDrift("after C11 rev 2 updates/verifications")
			prevState = afterRev2

			// Step 3: Tombstone rev 3 -> HouseholdState advances back to Count=0, closed 2026-06 still has ZERO drift.
			for _, tc := range []struct {
				curCol, revCol, key string
			}{
				{EvidenceRefCollection, EvidenceRefRevisionCollection, "ev-term-20y"},
				{ExtractionIntakeCollection, ExtractionIntakeRevisionCollection, "intake-term-20y"},
			} {
				if err := h.db.Update(ctx, func(w household.Writer) error {
					return storage.TombstoneDual(w, storage.DualWriteRequest{
						CurrentCollection:  tc.curCol,
						RevisionCollection: tc.revCol,
						EntityParts:        []string{tc.key},
						SchemaVersion:      1,
						Revision:           3,
						EffectiveAt:        "2026-07-07",
						RecordedAt:         t3,
					})
				}); err != nil {
					t.Fatalf("TombstoneDual(%s): %v", tc.curCol, err)
				}
			}
			afterTomb, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if afterTomb.Digest == prevState.Digest || afterTomb.EvidenceRefs.Count != 0 || afterTomb.ExtractionIntakes.Count != 0 {
				t.Fatalf("expected C11 counts=0 after tombstones, got %+v", afterTomb)
			}
			assertNoDrift("after C11 rev 3 tombstones")

			// Step 4 (Financial Case 6 positive control): Mutate canonical policy:term-20y ($1,000,000.00 -> $1,500,000.00).
			// MUST immediately flip changedSinceClose=true with changedDomainsSinceClose=["insurancePolicies"] while closedRecord stays byte-identical.
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				EffectiveAt:      "2026-07-10",
				ExpectedRevision: savedPol.Revision,
				ActorEntityID:    "person-alex",
				Payload: InsurancePolicy{
					ID:                "term-20y",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Pacific Mutual",
					PolicyNumber:      "TERM-2026-001",
					EmployerSponsored: false,
					InsuredEntityID:   "person-alex",
					OwnerEntityID:     "person-alex",
					CoverageAmount:    USDFromCents(1_500_000_00),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(1200_00),
					RenewalDate:       "2027-06-01",
					TermEndDate:       "2046-06-01",
				},
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(term-20y update): %v", err)
			}
			drifted, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month: "2026-06",
				AsOf:  "2026-07-16",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(after policy mutation): %v", err)
			}
			if !drifted.ChangedSinceClose {
				t.Fatalf("drifted.ChangedSinceClose = false, want true after insurancePolicies mutation")
			}
			if !slices.Equal(drifted.ChangedDomainsSinceClose, []string{"insurancePolicies"}) {
				t.Fatalf("drifted.ChangedDomainsSinceClose = %v, want [insurancePolicies]", drifted.ChangedDomainsSinceClose)
			}
			closedBytesAfter, err := json.Marshal(drifted.ClosedRecord)
			if err != nil {
				t.Fatalf("json.Marshal(drifted.ClosedRecord): %v", err)
			}
			if !bytes.Equal(closedBytesBefore, closedBytesAfter) {
				t.Fatalf("closedRecord mutated after C11 writes + insurancePolicies mutation")
			}
		})
	}
}

// TestMonthlyClose_CompletenessLegacy6GateByteIdenticalAndPersistedV1 verifies
// that when includeCompleteness and requireFinancialCompleteness are omitted or
// false, MonthlyCloseStatus and CloseMonth produce byte-identical 6-gate
// results with completenessSummary omitted even when completeness would fail
// (Case 2A unbound target), and persisted 6-gate v1 envelopes remain valid.
func TestMonthlyClose_CompletenessLegacy6GateByteIdenticalAndPersistedV1(t *testing.T) {
	ctx := context.Background()

	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)
			seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitVanguardBinding: true})

			omittedRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month: "2026-06",
				AsOf:  "2026-07-02",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(omitted): %v", err)
			}
			explicitFalseRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month:                        "2026-06",
				AsOf:                         "2026-07-02",
				IncludeCompleteness:          false,
				RequireFinancialCompleteness: false,
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(explicit false): %v", err)
			}

			assertCanonicalGateOrder(t, omittedRes.Gates)
			if omittedRes.Status != MonthlyCloseStatusReady || !omittedRes.CanClose {
				t.Fatalf("legacy status=%q canClose=%v blockers=%v, want ready/true", omittedRes.Status, omittedRes.CanClose, omittedRes.Blockers)
			}
			if omittedRes.CompletenessSummary != nil {
				t.Fatalf("expected nil completenessSummary in legacy mode, got %+v", omittedRes.CompletenessSummary)
			}

			omittedJSON, err := json.Marshal(omittedRes)
			if err != nil {
				t.Fatalf("Marshal(omittedRes): %v", err)
			}
			explicitFalseJSON, err := json.Marshal(explicitFalseRes)
			if err != nil {
				t.Fatalf("Marshal(explicitFalseRes): %v", err)
			}
			if !bytes.Equal(omittedJSON, explicitFalseJSON) {
				t.Fatalf("omitted vs explicit false JSON diverged:\nomitted: %s\nfalse:   %s", omittedJSON, explicitFalseJSON)
			}
			if strings.Contains(string(omittedJSON), "completenessSummary") || strings.Contains(string(omittedJSON), MonthlyCloseGateFinancialCompleteness) {
				t.Fatalf("legacy JSON unexpectedly exposed completeness fields: %s", omittedJSON)
			}

			// Legacy 6-gate CloseMonth succeeds and persists a v1 envelope without completenessSummary.
			closedEnv, err := h.CloseMonth(ctx, CloseMonthRequest{
				Month: "2026-06",
				AsOf:  "2026-07-02",
			})
			if err != nil {
				t.Fatalf("CloseMonth(legacy 6-gate): %v", err)
			}
			if closedEnv.SchemaVersion != MonthlyCloseSchemaVersion {
				t.Fatalf("schemaVersion = %d, want %d", closedEnv.SchemaVersion, MonthlyCloseSchemaVersion)
			}
			assertCanonicalGateOrder(t, closedEnv.Payload.Gates)
			if closedEnv.Payload.CompletenessSummary != nil {
				t.Fatalf("persisted legacy MonthlyClose should omit completenessSummary, got %+v", closedEnv.Payload.CompletenessSummary)
			}
			closedEnvJSON, err := json.Marshal(closedEnv)
			if err != nil {
				t.Fatalf("Marshal(closedEnv): %v", err)
			}
			if strings.Contains(string(closedEnvJSON), "completenessSummary") {
				t.Fatalf("persisted legacy envelope JSON contains completenessSummary: %s", closedEnvJSON)
			}

			// Verify full store integrity and reading persisted 6-gate closed record back.
			ver, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if !ver.Valid {
				t.Fatalf("Verify failed: %+v", ver.Issues)
			}

			for _, req := range []MonthlyCloseStatusRequest{
				{Month: "2026-06", AsOf: "2026-07-02"},
				{Month: "2026-06", AsOf: "2026-07-02", RequireFinancialCompleteness: true},
			} {
				closedStatus, err := h.MonthlyCloseStatus(ctx, req)
				if err != nil {
					t.Fatalf("MonthlyCloseStatus(closed, require=%v): %v", req.RequireFinancialCompleteness, err)
				}
				if closedStatus.Status != MonthlyCloseStatusClosed || closedStatus.CanClose {
					t.Fatalf("closed status = (%q, canClose=%v), want (closed, false)", closedStatus.Status, closedStatus.CanClose)
				}
				assertCanonicalGateOrder(t, closedStatus.Gates)
				if closedStatus.CompletenessSummary != nil {
					t.Fatalf("closed legacy record must keep nil completenessSummary, got %+v", closedStatus.CompletenessSummary)
				}
			}
		})
	}
}

// TestMonthlyClose_CompletenessAdvisoryWarnVsBlockingFail_Case2A verifies
// Financial Case 2A (unbound brokerage target account:vanguard-taxable):
//   - includeCompleteness=true, requireFinancialCompleteness=false -> advisory
//     warn (blocking=false), canClose=true, CloseMonth succeeds and persists 7 gates.
//   - requireFinancialCompleteness=true -> blocking fail (blocking=true),
//     canClose=false, CloseMonth fails with ErrInvalidInput naming
//     financial_completeness and zero mutation.
//   - completenessExcludedTargets=["account:vanguard-taxable"] excludes the
//     unbound target so requireFinancialCompleteness=true passes.
func TestMonthlyClose_CompletenessAdvisoryWarnVsBlockingFail_Case2A(t *testing.T) {
	ctx := context.Background()

	t.Run("advisory warn does not block close", func(t *testing.T) {
		for _, backend := range openBalanceSheetStores(t) {
			t.Run(backend.name, func(t *testing.T) {
				h := backend.open(t)
				seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitVanguardBinding: true})

				res, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
					Month:               "2026-06",
					AsOf:                "2026-07-02",
					IncludeCompleteness: true,
				})
				if err != nil {
					t.Fatalf("MonthlyCloseStatus(advisory): %v", err)
				}
				if res.Status != MonthlyCloseStatusReady || !res.CanClose {
					t.Fatalf("advisory status=%q canClose=%v blockers=%v, want ready/true", res.Status, res.CanClose, res.Blockers)
				}
				if len(res.Gates) != MonthlyCloseGateCountWithCompleteness {
					t.Fatalf("len(gates) = %d, want 7", len(res.Gates))
				}
				gate7 := res.Gates[6]
				if gate7.Code != MonthlyCloseGateFinancialCompleteness || gate7.Blocking || gate7.Status != MonthlyCloseGateStatusWarn {
					t.Fatalf("gate7 = %+v, want code=financial_completeness blocking=false status=warn", gate7)
				}
				if len(gate7.Details) == 0 {
					t.Fatalf("expected non-empty details on advisory warning gate7: %+v", gate7)
				}
				if res.CompletenessSummary == nil {
					t.Fatal("expected non-nil completenessSummary")
				}
				if res.CompletenessSummary.Status != CompletenessStatusMissingCoverage || res.CompletenessSummary.CloseReady || res.CompletenessSummary.StrictReconciled {
					t.Fatalf("unexpected completenessSummary: %+v", res.CompletenessSummary)
				}
				if !slices.Equal(res.CompletenessSummary.MissingCoverageRefs, []SourceTargetRef{"account:vanguard-taxable"}) {
					t.Fatalf("missingCoverageRefs = %v, want [account:vanguard-taxable]", res.CompletenessSummary.MissingCoverageRefs)
				}

				// Advisory CloseMonth succeeds and persists 7 gates + completenessSummary.
				closedEnv, err := h.CloseMonth(ctx, CloseMonthRequest{
					Month:               "2026-06",
					AsOf:                "2026-07-02",
					IncludeCompleteness: true,
				})
				if err != nil {
					t.Fatalf("CloseMonth(advisory): %v", err)
				}
				if len(closedEnv.Payload.Gates) != 7 || closedEnv.Payload.CompletenessSummary == nil {
					t.Fatalf("expected persisted 7 gates + completenessSummary: gates=%d summary=%+v", len(closedEnv.Payload.Gates), closedEnv.Payload.CompletenessSummary)
				}
				ver, err := h.Verify(ctx)
				if err != nil || !ver.Valid {
					t.Fatalf("Verify after advisory 7-gate close: valid=%v err=%v issues=%+v", ver.Valid, err, ver.Issues)
				}
			})
		}
	})

	t.Run("blocking fail blocks close and target exclusion unblocks", func(t *testing.T) {
		for _, backend := range openBalanceSheetStores(t) {
			t.Run(backend.name, func(t *testing.T) {
				h := backend.open(t)
				seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitVanguardBinding: true})

				res, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
					Month:                        "2026-06",
					AsOf:                         "2026-07-02",
					RequireFinancialCompleteness: true,
				})
				if err != nil {
					t.Fatalf("MonthlyCloseStatus(require): %v", err)
				}
				if res.Status != MonthlyCloseStatusNeedsReconciliation || res.CanClose {
					t.Fatalf("require status=%q canClose=%v, want needs_reconciliation/false", res.Status, res.CanClose)
				}
				if !slices.Equal(res.Blockers, []string{MonthlyCloseGateFinancialCompleteness}) {
					t.Fatalf("blockers = %v, want [financial_completeness]", res.Blockers)
				}
				if len(res.Gates) != MonthlyCloseGateCountWithCompleteness {
					t.Fatalf("len(gates) = %d, want 7", len(res.Gates))
				}
				gate7 := res.Gates[6]
				if gate7.Code != MonthlyCloseGateFinancialCompleteness || !gate7.Blocking || gate7.Status != MonthlyCloseGateStatusFail {
					t.Fatalf("gate7 = %+v, want code=financial_completeness blocking=true status=fail", gate7)
				}
				if res.CompletenessSummary == nil || res.CompletenessSummary.Status != CompletenessStatusMissingCoverage {
					t.Fatalf("unexpected completenessSummary: %+v", res.CompletenessSummary)
				}

				// CloseMonth fails with ErrInvalidInput naming financial_completeness and zero mutation.
				if _, err := h.CloseMonth(ctx, CloseMonthRequest{
					Month:                        "2026-06",
					AsOf:                         "2026-07-02",
					RequireFinancialCompleteness: true,
				}); !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("CloseMonth(require) err = %v, want ErrInvalidInput", err)
				} else if !strings.Contains(err.Error(), MonthlyCloseGateFinancialCompleteness) {
					t.Fatalf("CloseMonth(require) err = %q, want %q", err.Error(), MonthlyCloseGateFinancialCompleteness)
				}
				if cur, revs := countMonthlyCloseRows(t, h); cur != 0 || revs != 0 {
					t.Fatalf("CloseMonth(require) mutated store on failure: cur=%d revs=%d", cur, revs)
				}

				// Policy-excluding the unbound target unblocks requireFinancialCompleteness.
				excludedRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
					Month:                        "2026-06",
					AsOf:                         "2026-07-02",
					RequireFinancialCompleteness: true,
					CompletenessExcludedTargets:  []SourceTargetRef{"account:vanguard-taxable"},
				})
				if err != nil {
					t.Fatalf("MonthlyCloseStatus(excluded target): %v", err)
				}
				if excludedRes.Status != MonthlyCloseStatusReady || !excludedRes.CanClose {
					t.Fatalf("excluded status=%q canClose=%v blockers=%v, want ready/true", excludedRes.Status, excludedRes.CanClose, excludedRes.Blockers)
				}
				if excludedRes.Gates[6].Status != MonthlyCloseGateStatusPass {
					t.Fatalf("excluded gate7 = %+v, want pass", excludedRes.Gates[6])
				}
			})
		}
	})
}

// TestMonthlyClose_CompletenessAllowAuthorizedExceptionsTrueVsFalse verifies:
//   - allowAuthorizedExceptions omitted (default true) and explicit true map
//     complete_with_authorized_exceptions -> pass (with authorized fingerprints
//     in details) and allow close.
//   - allowAuthorizedExceptions=false maps complete_with_authorized_exceptions
//     -> fail (blocking CloseMonth when requireFinancialCompleteness=true, or
//     non-blocking fail when advisory includeCompleteness=true only).
//   - expired snooze boundary (asOf >= snoozedUntil) reverts to missing_coverage
//     and fails even when allowAuthorizedExceptions=true.
func TestMonthlyClose_CompletenessAllowAuthorizedExceptionsTrueVsFalse(t *testing.T) {
	ctx := context.Background()
	h := newCompletenessTestHousehold(t)
	seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitVanguardBinding: true})

	// Discover the exact missing-coverage fingerprint for account:vanguard-taxable.
	compBefore, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
		Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:   "2026-07-02",
	})
	if err != nil {
		t.Fatalf("AssessFinancialCompleteness: %v", err)
	}
	if len(compBefore.Findings) == 0 {
		t.Fatalf("expected missing-coverage finding for unbound vanguard-taxable")
	}

	// Snooze every missing-coverage finding until 2026-07-05 in C6 ExceptionState
	// (using 2026-07-05 so all other accounts remain fresh within default 7d maxStaleDays).
	authorizedFPs := make([]string, 0, len(compBefore.Findings))
	for _, f := range compBefore.Findings {
		authorizedFPs = append(authorizedFPs, f.Fingerprint)
		if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
			EffectiveAt: "2026-07-01",
			Payload: ExceptionState{
				Fingerprint:  f.Fingerprint,
				Status:       ExceptionStatusSnoozed,
				SnoozedUntil: "2026-07-05",
				Note:         "Manual quarterly brokerage statement verified",
			},
		}); err != nil {
			t.Fatalf("SaveExceptionState(%s): %v", f.Fingerprint, err)
		}
	}

	// 1. Default allowAuthorizedExceptions (nil -> true) + requireFinancialCompleteness=true -> pass.
	defaultRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:                        "2026-06",
		AsOf:                         "2026-07-02",
		RequireFinancialCompleteness: true,
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(default allowAuthorized): %v", err)
	}
	if defaultRes.Status != MonthlyCloseStatusReady || !defaultRes.CanClose {
		t.Fatalf("default allowAuthorized status=%q canClose=%v blockers=%v, want ready/true", defaultRes.Status, defaultRes.CanClose, defaultRes.Blockers)
	}
	if defaultRes.CompletenessSummary == nil || defaultRes.CompletenessSummary.Status != CompletenessStatusCompleteWithAuthorizedExceptions {
		t.Fatalf("completenessSummary = %+v, want complete_with_authorized_exceptions", defaultRes.CompletenessSummary)
	}
	if !defaultRes.CompletenessSummary.CloseReady || defaultRes.CompletenessSummary.StrictReconciled || defaultRes.CompletenessSummary.AuthorizedCount != len(authorizedFPs) {
		t.Fatalf("unexpected completenessSummary flags: %+v", defaultRes.CompletenessSummary)
	}
	gate7 := defaultRes.Gates[6]
	if gate7.Code != MonthlyCloseGateFinancialCompleteness || !gate7.Blocking || gate7.Status != MonthlyCloseGateStatusPass {
		t.Fatalf("gate7 = %+v, want blocking pass", gate7)
	}
	if !slices.Equal(gate7.Details, authorizedFPs) {
		t.Fatalf("gate7.Details = %v, want %v", gate7.Details, authorizedFPs)
	}

	// 2. Explicit allowAuthorizedExceptions=true matches default behavior.
	allowTrue := true
	explicitTrueRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:                        "2026-06",
		AsOf:                         "2026-07-02",
		RequireFinancialCompleteness: true,
		AllowAuthorizedExceptions:    &allowTrue,
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(explicit allowAuthorized=true): %v", err)
	}
	if explicitTrueRes.Status != MonthlyCloseStatusReady || explicitTrueRes.Gates[6].Status != MonthlyCloseGateStatusPass {
		t.Fatalf("explicit true status=%q gate7=%+v, want ready/pass", explicitTrueRes.Status, explicitTrueRes.Gates[6])
	}

	// 3. Explicit allowAuthorizedExceptions=false + requireFinancialCompleteness=true -> blocking fail.
	allowFalse := false
	strictRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:                        "2026-06",
		AsOf:                         "2026-07-02",
		RequireFinancialCompleteness: true,
		AllowAuthorizedExceptions:    &allowFalse,
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(allowAuthorized=false): %v", err)
	}
	if strictRes.Status != MonthlyCloseStatusNeedsReconciliation || strictRes.CanClose {
		t.Fatalf("allowAuthorized=false status=%q canClose=%v, want needs_reconciliation/false", strictRes.Status, strictRes.CanClose)
	}
	if !slices.Equal(strictRes.Blockers, []string{MonthlyCloseGateFinancialCompleteness}) {
		t.Fatalf("blockers = %v, want [financial_completeness]", strictRes.Blockers)
	}
	if strictRes.Gates[6].Status != MonthlyCloseGateStatusFail || !strictRes.Gates[6].Blocking {
		t.Fatalf("strictRes gate7 = %+v, want blocking fail", strictRes.Gates[6])
	}
	if !slices.Equal(strictRes.Gates[6].Details, authorizedFPs) {
		t.Fatalf("strictRes gate7.Details = %v, want %v", strictRes.Gates[6].Details, authorizedFPs)
	}
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month:                        "2026-06",
		AsOf:                         "2026-07-02",
		RequireFinancialCompleteness: true,
		AllowAuthorizedExceptions:    &allowFalse,
	}); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), MonthlyCloseGateFinancialCompleteness) {
		t.Fatalf("CloseMonth(allowAuthorized=false) err = %v, want ErrInvalidInput naming financial_completeness", err)
	}
	if cur, revs := countMonthlyCloseRows(t, h); cur != 0 || revs != 0 {
		t.Fatalf("CloseMonth(allowAuthorized=false) mutated store: cur=%d revs=%d", cur, revs)
	}

	// 4. Advisory includeCompleteness=true + allowAuthorizedExceptions=false -> non-blocking fail, canClose=true.
	advisoryStrictRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:                     "2026-06",
		AsOf:                      "2026-07-02",
		IncludeCompleteness:       true,
		AllowAuthorizedExceptions: &allowFalse,
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(advisory allowAuthorized=false): %v", err)
	}
	if advisoryStrictRes.Status != MonthlyCloseStatusReady || !advisoryStrictRes.CanClose {
		t.Fatalf("advisory allowAuthorized=false status=%q canClose=%v, want ready/true", advisoryStrictRes.Status, advisoryStrictRes.CanClose)
	}
	if advisoryStrictRes.Gates[6].Blocking || advisoryStrictRes.Gates[6].Status != MonthlyCloseGateStatusFail {
		t.Fatalf("advisory strict gate7 = %+v, want blocking=false status=fail", advisoryStrictRes.Gates[6])
	}

	// 5. Snooze expiry boundary (asOf = 2026-07-05 >= snoozedUntil 2026-07-05) reverts to missing_coverage -> fail.
	expiredRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:                        "2026-06",
		AsOf:                         "2026-07-05",
		RequireFinancialCompleteness: true,
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(expired snooze): %v", err)
	}
	if expiredRes.Status != MonthlyCloseStatusNeedsReconciliation || expiredRes.CanClose {
		t.Fatalf("expired snooze status=%q canClose=%v, want needs_reconciliation/false", expiredRes.Status, expiredRes.CanClose)
	}
	if expiredRes.CompletenessSummary == nil || expiredRes.CompletenessSummary.Status != CompletenessStatusMissingCoverage {
		t.Fatalf("expired snooze summary = %+v, want missing_coverage", expiredRes.CompletenessSummary)
	}
	if expiredRes.Gates[6].Status != MonthlyCloseGateStatusFail {
		t.Fatalf("expired snooze gate7 = %+v, want fail", expiredRes.Gates[6])
	}
}

// TestMonthlyClose_CompletenessCase1Ready7GateCloseAndPolicyExcluded verifies
// Case 1 full 8-domain complete_reconciled 7-gate close across memory and
// SQLite stores, plus policy_excluded -> not_applicable mapping.
func TestMonthlyClose_CompletenessCase1Ready7GateCloseAndPolicyExcluded(t *testing.T) {
	ctx := context.Background()

	for _, backend := range openBalanceSheetStores(t) {
		t.Run(backend.name, func(t *testing.T) {
			h := backend.open(t)
			seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})

			// Policy-excluding all 8 domains maps financial_completeness -> not_applicable.
			excludedRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month:                        "2026-06",
				AsOf:                         "2026-07-02",
				RequireFinancialCompleteness: true,
				CompletenessExcludedDomains: []string{
					CompletenessDomainCheckingSavings,
					CompletenessDomainCreditCards,
					CompletenessDomainBrokerage,
					CompletenessDomainRetirement,
					CompletenessDomainHSA,
					CompletenessDomainPayroll,
					CompletenessDomainLoans,
					CompletenessDomainBudget,
				},
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(all excluded): %v", err)
			}
			if excludedRes.Status != MonthlyCloseStatusReady || !excludedRes.CanClose {
				t.Fatalf("all excluded status=%q canClose=%v, want ready/true", excludedRes.Status, excludedRes.CanClose)
			}
			if excludedRes.Gates[6].Code != MonthlyCloseGateFinancialCompleteness || excludedRes.Gates[6].Status != MonthlyCloseGateStatusNotApplicable {
				t.Fatalf("all excluded gate7 = %+v, want not_applicable", excludedRes.Gates[6])
			}
			if excludedRes.CompletenessSummary == nil || excludedRes.CompletenessSummary.Status != CompletenessStatusPolicyExcluded {
				t.Fatalf("all excluded summary = %+v, want policy_excluded", excludedRes.CompletenessSummary)
			}

			// Full Case 1 evaluation with requireFinancialCompleteness=true -> ready + 7 gates + complete_reconciled.
			readyRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month:                        "2026-06",
				AsOf:                         "2026-07-02",
				RequireFinancialCompleteness: true,
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(Case 1 ready): %v", err)
			}
			if readyRes.Status != MonthlyCloseStatusReady || !readyRes.CanClose || len(readyRes.Blockers) != 0 {
				t.Fatalf("Case 1 status=%q canClose=%v blockers=%v, want ready/true/[]", readyRes.Status, readyRes.CanClose, readyRes.Blockers)
			}
			if len(readyRes.Gates) != MonthlyCloseGateCountWithCompleteness {
				t.Fatalf("len(gates) = %d, want 7", len(readyRes.Gates))
			}
			gate7 := readyRes.Gates[6]
			if gate7.Code != MonthlyCloseGateFinancialCompleteness || !gate7.Blocking || gate7.Status != MonthlyCloseGateStatusPass || len(gate7.Details) != 0 {
				t.Fatalf("Case 1 gate7 = %+v, want blocking pass with nil details", gate7)
			}
			if readyRes.CompletenessSummary == nil {
				t.Fatal("Case 1 completenessSummary is nil")
			}
			cs := readyRes.CompletenessSummary
			if cs.Period != (DateRange{From: "2026-06-01", Through: "2026-06-30"}) ||
				cs.AsOf != "2026-07-02" ||
				cs.Status != CompletenessStatusCompleteReconciled ||
				!cs.CloseReady ||
				!cs.StrictReconciled ||
				cs.OpenBlockingCount != 0 ||
				cs.AuthorizedCount != 0 ||
				cs.PendingSettlements != 0 ||
				len(cs.MissingCoverageRefs) != 0 {
				t.Fatalf("unexpected Case 1 completenessSummary: %+v", cs)
			}

			// CloseMonth persists immutable revision-1 v1 MonthlyClose with 7 gates and CompletenessSummary.
			closedEnv, err := h.CloseMonth(ctx, CloseMonthRequest{
				Month:                        "2026-06",
				AsOf:                         "2026-07-02",
				RequireFinancialCompleteness: true,
				Notes:                        "Case 1 7-gate close",
			})
			if err != nil {
				t.Fatalf("CloseMonth(Case 1 7-gate): %v", err)
			}
			if closedEnv.SchemaVersion != MonthlyCloseSchemaVersion || closedEnv.Revision != "1" {
				t.Fatalf("unexpected envelope header: %+v", closedEnv)
			}
			if len(closedEnv.Payload.Gates) != 7 || closedEnv.Payload.Gates[6].Code != MonthlyCloseGateFinancialCompleteness {
				t.Fatalf("persisted gates = %+v, want 7 gates with financial_completeness", closedEnv.Payload.Gates)
			}
			if closedEnv.Payload.CompletenessSummary == nil || closedEnv.Payload.CompletenessSummary.Status != CompletenessStatusCompleteReconciled {
				t.Fatalf("persisted completenessSummary = %+v, want complete_reconciled", closedEnv.Payload.CompletenessSummary)
			}

			ver, err := h.Verify(ctx)
			if err != nil || !ver.Valid {
				t.Fatalf("Verify after 7-gate close: valid=%v err=%v issues=%+v", ver.Valid, err, ver.Issues)
			}

			// Re-reading closed status returns persisted 7 gates + CompletenessSummary and passes strict JSON round-trip.
			closedStatus, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month: "2026-06",
				AsOf:  "2026-07-02",
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus(closed 7-gate): %v", err)
			}
			if closedStatus.Status != MonthlyCloseStatusClosed || closedStatus.CanClose || closedStatus.ChangedSinceClose {
				t.Fatalf("unexpected closedStatus: status=%q canClose=%v changed=%v", closedStatus.Status, closedStatus.CanClose, closedStatus.ChangedSinceClose)
			}
			if len(closedStatus.Gates) != 7 || closedStatus.CompletenessSummary == nil || closedStatus.CompletenessSummary.Status != CompletenessStatusCompleteReconciled {
				t.Fatalf("closedStatus missing 7-gate completeness data: gates=%d summary=%+v", len(closedStatus.Gates), closedStatus.CompletenessSummary)
			}
			rawStatus, err := json.Marshal(closedStatus)
			if err != nil {
				t.Fatalf("Marshal(closedStatus): %v", err)
			}
			var decodedStatus MonthlyCloseStatusResult
			if err := json.Unmarshal(rawStatus, &decodedStatus); err != nil {
				t.Fatalf("Unmarshal(closedStatus 7-gate): %v", err)
			}
			if len(decodedStatus.Gates) != 7 || decodedStatus.CompletenessSummary == nil {
				t.Fatalf("decoded closedStatus lost 7-gate completeness data: %+v", decodedStatus)
			}
		})
	}
}

// TestMonthlyClose_CompletenessStalePendingAmbiguousUnreconciled verifies that
// stale sync, pending settlement, ambiguity, and unreconciled discrepancy all
// fail gate 7 when requireFinancialCompleteness=true and emit warn when
// includeCompleteness=true only.
func TestMonthlyClose_CompletenessStalePendingAmbiguousUnreconciled(t *testing.T) {
	ctx := context.Background()

	t.Run("stale sync blocks require and warns advisory", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		maxStale1 := 1
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{checkingMaxStale: &maxStale1})

		reqRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:                        "2026-06",
			AsOf:                         "2026-07-02",
			RequireFinancialCompleteness: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(stale require): %v", err)
		}
		if reqRes.CanClose || reqRes.Gates[6].Status != MonthlyCloseGateStatusFail || reqRes.CompletenessSummary.Status != CompletenessStatusStale {
			t.Fatalf("stale require: canClose=%v gate7=%+v summary=%+v", reqRes.CanClose, reqRes.Gates[6], reqRes.CompletenessSummary)
		}

		advRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:               "2026-06",
			AsOf:                "2026-07-02",
			IncludeCompleteness: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(stale advisory): %v", err)
		}
		if !advRes.CanClose || advRes.Gates[6].Status != MonthlyCloseGateStatusWarn || advRes.Gates[6].Blocking {
			t.Fatalf("stale advisory: canClose=%v gate7=%+v", advRes.CanClose, advRes.Gates[6])
		}
	})

	t.Run("pending settlement blocks require and warns advisory", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})

		if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
			SourceID: "agg-banks",
			BankTransactions: []NormalizedBankTransaction{{
				ExternalRecordID: "pend-chk-1",
				TargetRef:        "bank:checking",
				Status:           SourceRecordStatePending,
				EffectiveDate:    "2026-06-30",
				ObservedAt:       "2026-06-30T18:00:00Z",
				Amount:           USDFromCents(-4200),
				Payee:            "Pending Coffee",
			}},
		}); err != nil {
			t.Fatalf("IngestNormalizedBatch(pending): %v", err)
		}

		reqRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:                        "2026-06",
			AsOf:                         "2026-07-02",
			RequireFinancialCompleteness: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(pending require): %v", err)
		}
		if reqRes.CanClose || reqRes.Gates[6].Status != MonthlyCloseGateStatusFail || reqRes.CompletenessSummary.Status != CompletenessStatusAwaitingSettlement || reqRes.CompletenessSummary.PendingSettlements < 1 {
			t.Fatalf("pending require: canClose=%v gate7=%+v summary=%+v", reqRes.CanClose, reqRes.Gates[6], reqRes.CompletenessSummary)
		}

		advRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:               "2026-06",
			AsOf:                "2026-07-02",
			IncludeCompleteness: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(pending advisory): %v", err)
		}
		if !advRes.CanClose || advRes.Gates[6].Status != MonthlyCloseGateStatusWarn {
			t.Fatalf("pending advisory: canClose=%v gate7=%+v", advRes.CanClose, advRes.Gates[6])
		}
	})

	t.Run("ambiguity blocks require and warns advisory", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitBankReconcile: true})

		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "CHK-CONFLICT-4219",
			Date:        "2026-06-18",
			Name:        "Corner Market Coffee",
			Cents:       -4219,
		})
		if err := h.db.Update(ctx, func(tx household.Writer) error {
			return budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
				Destination: "checking",
				Date:        "2026-06-30",
				Cents:       1147546,
			})
		}); err != nil {
			t.Fatal(err)
		}
		closeAmt := USDFromCents(1147546)
		if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
			Destination: "checking",
			Date:        "2026-06-30",
			Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
			BankClose:   &closeAmt,
		}); err != nil {
			t.Fatal(err)
		}
		for _, rule := range []MerchantRule{
			{ID: "rule-market", PayeeContains: "Market", Category: "groceries"},
			{ID: "rule-coffee", PayeeContains: "Coffee", Category: "dining"},
		} {
			if _, err := h.SaveMerchantRule(ctx, rule); err != nil {
				t.Fatalf("SaveMerchantRule(%s): %v", rule.ID, err)
			}
		}

		reqRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:                        "2026-06",
			AsOf:                         "2026-07-02",
			RequireFinancialCompleteness: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(ambiguous require): %v", err)
		}
		if reqRes.CanClose || reqRes.Gates[6].Status != MonthlyCloseGateStatusFail || reqRes.CompletenessSummary.Status != CompletenessStatusAmbiguous {
			t.Fatalf("ambiguous require: canClose=%v gate7=%+v summary=%+v", reqRes.CanClose, reqRes.Gates[6], reqRes.CompletenessSummary)
		}

		advRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:               "2026-06",
			AsOf:                "2026-07-02",
			IncludeCompleteness: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(ambiguous advisory): %v", err)
		}
		if !advRes.CanClose || advRes.Gates[6].Status != MonthlyCloseGateStatusWarn {
			t.Fatalf("ambiguous advisory: canClose=%v gate7=%+v", advRes.CanClose, advRes.Gates[6])
		}
	})

	t.Run("unreconciled discrepancy blocks require and warns advisory", func(t *testing.T) {
		h := newCompletenessTestHousehold(t)
		seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{omitBankReconcile: true})
		// Record a $1,000.00 principal payment on 2026-06-15 so canonical lender register drops to $249,000.00
		// while the A1 liability SourceRecord on 2026-06-30 still reports $250,000.00, keeping all 6 legacy gates passing.
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "CHK-MTG-1",
			Date:        "2026-06-15",
			Name:        "Mortgage Payment",
			Cents:       -100000,
			LoanPayment: &budget.LoanPayment{LoanID: "mortgage", Principal: 100000},
		})
		if err := h.db.Update(ctx, func(tx household.Writer) error {
			return budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
				Destination: "checking",
				Date:        "2026-06-30",
				Cents:       1051765,
			})
		}); err != nil {
			t.Fatal(err)
		}
		closeAmt := USDFromCents(1051765)
		if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
			Destination: "checking",
			Date:        "2026-06-30",
			Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
			BankClose:   &closeAmt,
		}); err != nil {
			t.Fatal(err)
		}

		reqRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:                        "2026-06",
			AsOf:                         "2026-07-02",
			RequireFinancialCompleteness: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(unreconciled require): %v", err)
		}
		if reqRes.CanClose || reqRes.Gates[6].Status != MonthlyCloseGateStatusFail || reqRes.CompletenessSummary.Status != CompletenessStatusUnreconciled {
			t.Fatalf("unreconciled require: canClose=%v gate7=%+v summary=%+v", reqRes.CanClose, reqRes.Gates[6], reqRes.CompletenessSummary)
		}

		advRes, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:               "2026-06",
			AsOf:                "2026-07-02",
			IncludeCompleteness: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(unreconciled advisory): %v", err)
		}
		if !advRes.CanClose || advRes.Gates[6].Status != MonthlyCloseGateStatusWarn {
			t.Fatalf("unreconciled advisory: canClose=%v gate7=%+v", advRes.CanClose, advRes.Gates[6])
		}
	})
}
