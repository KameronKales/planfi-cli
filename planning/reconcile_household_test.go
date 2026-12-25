package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// reconcileInstrumentedStore wraps any household.Store to count View/Update
// calls, count Put/Delete mutations, and optionally inject a deterministic
// mid-transaction failure on a target collection to prove atomic rollback.
type reconcileInstrumentedStore struct {
	inner        household.Store
	views        atomic.Int64
	updates      atomic.Int64
	puts         atomic.Int64
	deletes      atomic.Int64
	mu           sync.Mutex
	failPutCol   string
	failPutErr   error
	failPutArmed bool
}

func newReconcileInstrumentedStore(inner household.Store) *reconcileInstrumentedStore {
	return &reconcileInstrumentedStore{inner: inner}
}

func (s *reconcileInstrumentedStore) resetCounts() {
	s.views.Store(0)
	s.updates.Store(0)
	s.puts.Store(0)
	s.deletes.Store(0)
}

func (s *reconcileInstrumentedStore) armFailPut(collection string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failPutCol = collection
	s.failPutErr = err
	s.failPutArmed = true
}

func (s *reconcileInstrumentedStore) disarmFailPut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failPutArmed = false
}

func (s *reconcileInstrumentedStore) View(ctx context.Context, fn func(household.Reader) error) error {
	s.views.Add(1)
	return s.inner.View(ctx, fn)
}

func (s *reconcileInstrumentedStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	s.updates.Add(1)
	return s.inner.Update(ctx, func(w household.Writer) error {
		return fn(&reconcileInstrumentedWriter{Writer: w, store: s})
	})
}

func (s *reconcileInstrumentedStore) Close() error {
	return s.inner.Close()
}

type reconcileInstrumentedWriter struct {
	household.Writer
	store *reconcileInstrumentedStore
}

func (w *reconcileInstrumentedWriter) Put(k household.Key, v []byte) error {
	w.store.mu.Lock()
	shouldFail := w.store.failPutArmed && (w.store.failPutCol == "" || k.Collection == w.store.failPutCol)
	failErr := w.store.failPutErr
	w.store.mu.Unlock()
	if shouldFail {
		return failErr
	}
	w.store.puts.Add(1)
	return w.Writer.Put(k, v)
}

func (w *reconcileInstrumentedWriter) Delete(k household.Key) error {
	w.store.deletes.Add(1)
	return w.Writer.Delete(k)
}

func newReconcileTestStore(t *testing.T, backend string) (*Household, *reconcileInstrumentedStore) {
	t.Helper()
	var raw household.Store
	switch backend {
	case "memory":
		raw = memory.New()
	case "sqlite":
		dbPath := filepath.Join(t.TempDir(), "reconcile.db")
		hTmp, err := Open(t.Context(), dbPath)
		if err != nil {
			t.Fatalf("Open sqlite: %v", err)
		}
		raw = hTmp.db
	default:
		t.Fatalf("unknown backend %q", backend)
	}
	inst := newReconcileInstrumentedStore(raw)
	h, err := WithStore(inst)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h, inst
}

func reconcileBoolPtr(v bool) *bool { return &v }

func mustMarshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return raw
}

func clearPostingAllocationsForTest(t *testing.T, ctx context.Context, h *Household, dest, fitID string) {
	t.Helper()
	if err := h.db.Update(ctx, func(tx household.Writer) error {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return err
		}
		for _, p := range plan.BankPostings {
			if p.Destination == dest && p.FITID == fitID && !p.Deleted {
				p.Allocations = nil
				p.MerchantRuleID = ""
				p.MerchantRuleRevision = ""
				return budget.SaveBankPosting(ctx, tx, p)
			}
		}
		return errors.New("posting not found")
	}); err != nil {
		t.Fatalf("clearPostingAllocations(%s, %s): %v", dest, fitID, err)
	}
}

func countActiveBankPostings(t *testing.T, ctx context.Context, h *Household) int {
	t.Helper()
	var n int
	if err := h.db.View(ctx, func(tx household.Reader) error {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return err
		}
		for _, p := range plan.BankPostings {
			if !p.Deleted {
				n++
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("countActiveBankPostings: %v", err)
	}
	return n
}

func findBankPostingForTest(t *testing.T, ctx context.Context, h *Household, dest, fitID string) budget.BankPosting {
	t.Helper()
	var found budget.BankPosting
	var ok bool
	if err := h.db.View(ctx, func(tx household.Reader) error {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return err
		}
		for _, p := range plan.BankPostings {
			if p.Destination == dest && p.FITID == fitID && !p.Deleted {
				found = p
				ok = true
				return nil
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("findBankPosting: %v", err)
	}
	if !ok {
		t.Fatalf("bank posting (%s, %s) not found", dest, fitID)
	}
	return found
}

// ---------------------------------------------------------------------------
// 1. Strict JSON Decoding, Defaults & Validation
// ---------------------------------------------------------------------------

func TestReconcileHouseholdRequestDecodeAndValidate(t *testing.T) {
	t.Run("defaults and canonical sorting", func(t *testing.T) {
		raw := []byte(`{
			"period": {"from": "2026-06-01", "through": "2026-06-30"},
			"asOf": "2026-07-02",
			"domains": ["budget", "checking_savings", "budget"],
			"targets": ["bank:visa", "bank:checking", "bank:visa"],
			"excludedDomains": ["loans"],
			"excludedTargets": ["loan:mortgage"],
			"actorEntityId": "alex",
			"sourceDocId": "doc-1",
			"proposalId": "prop-1"
		}`)
		var req HouseholdReconciliationRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if !req.EffectiveApplyMerchantRules() || !req.EffectiveApplyTransferPairing() || !req.EffectiveSyncExceptions() {
			t.Fatalf("defaults must all be true: merchant=%v pairing=%v sync=%v",
				req.EffectiveApplyMerchantRules(), req.EffectiveApplyTransferPairing(), req.EffectiveSyncExceptions())
		}
		wantDomains := []string{CompletenessDomainCheckingSavings, CompletenessDomainBudget}
		if !slices.Equal(req.Domains, wantDomains) {
			t.Fatalf("Domains = %v, want %v", req.Domains, wantDomains)
		}
		wantTargets := []SourceTargetRef{"bank:checking", "bank:visa"}
		if !slices.Equal(req.Targets, wantTargets) {
			t.Fatalf("Targets = %v, want %v", req.Targets, wantTargets)
		}
		if req.ActorEntityID != "alex" || req.SourceDocID != "doc-1" || req.ProposalID != "prop-1" {
			t.Fatalf("provenance mismatch: %+v", req)
		}
	})

	t.Run("explicit false toggles", func(t *testing.T) {
		raw := []byte(`{
			"period": {"from": "2026-06-01", "through": "2026-06-30"},
			"asOf": "2026-07-02",
			"applyMerchantRules": false,
			"applyTransferPairing": false,
			"syncExceptions": false
		}`)
		var req HouseholdReconciliationRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if req.EffectiveApplyMerchantRules() || req.EffectiveApplyTransferPairing() || req.EffectiveSyncExceptions() {
			t.Fatalf("explicit false flags must be respected")
		}
	})

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"unknown field", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","bogus":1}`},
		{"duplicate key", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","asOf":"2026-07-03"}`},
		{"null applyMerchantRules", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","applyMerchantRules":null}`},
		{"null domains", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","domains":null}`},
		{"blank actorEntityId", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","actorEntityId":"   "}`},
		{"blank sourceDocId", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","sourceDocId":""}`},
		{"blank proposalId", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","proposalId":""}`},
		{"bad domain", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","domains":["crypto"]}`},
		{"negative fee", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","maxTransferFee":"-1.00"}`},
		{"secret in actorEntityId", `{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","actorEntityId":"sk_live_1234567890abcdef123456"}`},
		{"inverted period", `{"period":{"from":"2026-06-30","through":"2026-06-01"},"asOf":"2026-07-02"}`},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			var req HouseholdReconciliationRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for %s, got %v", tc.name, err)
			}
		})
	}

	for _, act := range []string{
		ReconciliationExceptionActionOpened,
		ReconciliationExceptionActionUpdated,
		ReconciliationExceptionActionUnchanged,
		ReconciliationExceptionActionPreservedAuthorized,
		ReconciliationExceptionActionAutoResolved,
		ReconciliationExceptionActionReopened,
	} {
		if !IsValidReconciliationExceptionAction(act) {
			t.Fatalf("expected valid action %q", act)
		}
	}
	if IsValidReconciliationExceptionAction("deleted") {
		t.Fatal("unexpected valid action")
	}
}

// ---------------------------------------------------------------------------
// 2. Case 1: Exact Whole-Household Reconciliation, Preview==Commit Parity,
//    Zero Double-Counting, Zero Synthetic Postings, and Strict Idempotency
// ---------------------------------------------------------------------------

func TestReconcileHouseholdCase1AndIdempotency(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, inst := newReconcileTestStore(t, backend)
			seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})
			// Record Visa opening/closing ledger balances (-$450.00 -> $0.00) so
			// NetWorthBridge(2026-05-31, 2026-06-30) observes the credit card payoff.
			if err := h.db.Update(ctx, func(tx household.Writer) error {
				if err := budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
					Destination: "visa", Date: "2026-05-31", Cents: -45000,
				}); err != nil {
					return err
				}
				return budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
					Destination: "visa", Date: "2026-06-30", Cents: 0,
				})
			}); err != nil {
				t.Fatal(err)
			}

			// Make CHK-GROC-1 uncategorized and install 1 verified merchant rule so
			// Stage (c) applies rule-groceries during reconciliation.
			clearPostingAllocationsForTest(t, ctx, h, "checking", "CHK-GROC-1")
			if _, err := h.SaveMerchantRule(ctx, MerchantRule{
				ID:            "rule-groceries",
				PayeeContains: "Whole Foods",
				Category:      "groceries",
				Destination:   "checking",
			}); err != nil {
				t.Fatalf("SaveMerchantRule: %v", err)
			}
			// Also add a broad rule matching "Vanguard" to prove Stage (b) links
			// CHK-BROK-1 as CrossAccountLink BEFORE Stage (c) so merchant rules
			// never categorize a cross-account brokerage transfer as an expense.
			if _, err := h.SaveMerchantRule(ctx, MerchantRule{
				ID:            "rule-vanguard-trap",
				PayeeContains: "Vanguard",
				Category:      "misc-fees",
				Destination:   "checking",
			}); err != nil {
				t.Fatalf("SaveMerchantRule(trap): %v", err)
			}

			postingCountBefore := countActiveBankPostings(t, ctx, h)
			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(before): %v", err)
			}

			req := HouseholdReconciliationRequest{
				Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
				AsOf:   "2026-07-02",
			}

			// 1. PreviewHouseholdReconciliation must run strictly read-only (0 Update tx,
			//    0 Put/Delete, byte-identical HouseholdState.Digest) and be deterministic.
			inst.resetCounts()
			preview1, err := h.PreviewHouseholdReconciliation(ctx, req)
			if err != nil {
				t.Fatalf("PreviewHouseholdReconciliation(1): %v", err)
			}
			if inst.updates.Load() != 0 || inst.puts.Load() != 0 || inst.deletes.Load() != 0 {
				t.Fatalf("preview mutated store: updates=%d puts=%d deletes=%d",
					inst.updates.Load(), inst.puts.Load(), inst.deletes.Load())
			}
			if !preview1.DryRun || preview1.Applied {
				t.Fatalf("preview flags = (dryRun=%v, applied=%v), want (true, false)", preview1.DryRun, preview1.Applied)
			}

			preview2, err := h.PreviewHouseholdReconciliation(ctx, req)
			if err != nil {
				t.Fatalf("PreviewHouseholdReconciliation(2): %v", err)
			}
			if !bytes.Equal(mustMarshalJSON(t, preview1), mustMarshalJSON(t, preview2)) {
				t.Fatalf("repeated PreviewHouseholdReconciliation must be byte-identical")
			}

			stateAfterPreview, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after preview): %v", err)
			}
			if stateAfterPreview.Digest != stateBefore.Digest {
				t.Fatalf("preview changed OverallDigest: before=%s after=%s",
					stateBefore.Digest, stateAfterPreview.Digest)
			}

			// 2. Commit via ReconcileHousehold and verify exact preview==commit parity.
			commit, err := h.ReconcileHousehold(ctx, req)
			if err != nil {
				t.Fatalf("ReconcileHousehold(1): %v", err)
			}
			if commit.DryRun || !commit.Applied {
				t.Fatalf("commit flags = (dryRun=%v, applied=%v), want (false, true)", commit.DryRun, commit.Applied)
			}

			// Verify exact Case 1 counts & preview==commit parity.
			if len(commit.BankTransfersPaired) != 1 || !commit.BankTransfersPaired[0].CardPayment {
				t.Fatalf("BankTransfersPaired = %+v, want 1 card payment pair", commit.BankTransfersPaired)
			}
			if commit.CrossAccountLinkedCount != 2 {
				t.Fatalf("CrossAccountLinkedCount = %d, want 2 (brokerage contribution + payroll net deposit)", commit.CrossAccountLinkedCount)
			}
			if commit.AmbiguousMatchCount != 0 {
				t.Fatalf("AmbiguousMatchCount = %d, want 0", commit.AmbiguousMatchCount)
			}
			if len(commit.CrossAccountMatches) != 5 {
				t.Fatalf("len(CrossAccountMatches) = %d, want 5 (1 card, 1 brokerage, 1 payroll net, 2 payroll 401k/HSA)", len(commit.CrossAccountMatches))
			}
			if commit.MerchantRulesApplied != 1 || commit.MerchantRuleConflicts != 0 {
				t.Fatalf("merchant rules = (applied=%d, conflicts=%d), want (1, 0)", commit.MerchantRulesApplied, commit.MerchantRuleConflicts)
			}
			if commit.ExceptionsOpened != 0 || commit.ExceptionsUpdated != 0 || commit.ExceptionsUnchanged != 0 ||
				commit.ExceptionsAutoResolved != 0 || commit.ExceptionsReopened != 0 || len(commit.ExceptionActions) != 0 {
				t.Fatalf("expected 0 exception actions, got %+v", commit.ExceptionActions)
			}
			if commit.Completeness.Status != CompletenessStatusCompleteReconciled || !commit.Completeness.CloseReady || !commit.Completeness.StrictReconciled {
				t.Fatalf("completeness = (%s, closeReady=%v, strict=%v), want complete_reconciled",
					commit.Completeness.Status, commit.Completeness.CloseReady, commit.Completeness.StrictReconciled)
			}

			// Preview == Commit parity assertions.
			if len(preview1.BankTransfersPaired) != len(commit.BankTransfersPaired) ||
				preview1.BankTransfersPaired[0].TransferID != commit.BankTransfersPaired[0].TransferID ||
				preview1.BankTransfersPaired[0].CardPayment != commit.BankTransfersPaired[0].CardPayment {
				t.Fatalf("preview/commit BankTransfersPaired mismatch: preview=%+v commit=%+v",
					preview1.BankTransfersPaired, commit.BankTransfersPaired)
			}
			if !bytes.Equal(mustMarshalJSON(t, preview1.CrossAccountMatches), mustMarshalJSON(t, commit.CrossAccountMatches)) {
				t.Fatalf("preview/commit CrossAccountMatches mismatch")
			}
			if preview1.CrossAccountLinkedCount != commit.CrossAccountLinkedCount ||
				preview1.AmbiguousMatchCount != commit.AmbiguousMatchCount ||
				preview1.MerchantRulesApplied != commit.MerchantRulesApplied ||
				preview1.MerchantRuleConflicts != commit.MerchantRuleConflicts ||
				!bytes.Equal(mustMarshalJSON(t, preview1.ExceptionActions), mustMarshalJSON(t, commit.ExceptionActions)) ||
				!bytes.Equal(mustMarshalJSON(t, preview1.Completeness), mustMarshalJSON(t, commit.Completeness)) {
				t.Fatalf("preview/commit result mismatch")
			}

			// Verify zero synthetic balancing transactions were created.
			if gotPostings := countActiveBankPostings(t, ctx, h); gotPostings != postingCountBefore {
				t.Fatalf("active bank postings changed from %d to %d (balancing transaction forbidden)", postingCountBefore, gotPostings)
			}

			// Verify brokerage posting got CrossAccountLink and NOT merchant rule-vanguard-trap.
			brokPosting := findBankPostingForTest(t, ctx, h, "checking", "CHK-BROK-1")
			if brokPosting.CrossAccountLink == nil || brokPosting.CrossAccountLink.Kind != budget.CrossAccountLinkInvestmentContribution {
				t.Fatalf("CHK-BROK-1 missing CrossAccountLink: %+v", brokPosting.CrossAccountLink)
			}
			if brokPosting.MerchantRuleID != "" || len(brokPosting.Allocations) != 0 {
				t.Fatalf("CHK-BROK-1 must not be categorized by merchant rule: rule=%q allocs=%+v",
					brokPosting.MerchantRuleID, brokPosting.Allocations)
			}
			// Verify grocery posting got rule-groceries.
			grocPosting := findBankPostingForTest(t, ctx, h, "checking", "CHK-GROC-1")
			if grocPosting.MerchantRuleID != "rule-groceries" || len(grocPosting.Allocations) != 1 || grocPosting.Allocations[0].Category != "groceries" {
				t.Fatalf("CHK-GROC-1 expected rule-groceries, got rule=%q allocs=%+v",
					grocPosting.MerchantRuleID, grocPosting.Allocations)
			}

			// Verify Budget zero double-counting (Case 1 exact cents):
			// Income = $3,215.48, Expenses = $247.83, Transfers = -$1,450.00, Net = +$1,517.65.
			bm, err := h.MonthlyBudget(ctx, "2026-06")
			if err != nil {
				t.Fatalf("MonthlyBudget(2026-06): %v", err)
			}
			if bm.Income.Cents() != 321548 || bm.Expenses.Cents() != 24783 ||
				bm.Transfers.Cents() != -145000 || bm.NetChange.Cents() != 151765 {
				t.Fatalf("Budget 2026-06 = %+v, want income=321548 expenses=24783 transfers=-145000 netChange=151765", bm)
			}

			// Verify NetWorthBridge unexplained residual == $0.00.
			bridge, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
				FromDate: "2026-05-31",
				ToDate:   "2026-06-30",
			})
			if err != nil {
				t.Fatalf("NetWorthBridge: %v", err)
			}
			if bridge.UnexplainedResidual.Cents() != 0 {
				t.Fatalf("NetWorthBridge.UnexplainedResidual = %s, want $0.00", bridge.UnexplainedResidual)
			}

			// Verify C7 MonthlyCloseStatus 7th gate passes.
			mcs, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
				Month:                        "2026-06",
				AsOf:                         "2026-07-02",
				RequireFinancialCompleteness: true,
			})
			if err != nil {
				t.Fatalf("MonthlyCloseStatus: %v", err)
			}
			if !mcs.CanClose || mcs.Status != MonthlyCloseStatusReady {
				t.Fatalf("MonthlyCloseStatus = (%s, canClose=%v, blockers=%v), want ready/true",
					mcs.Status, mcs.CanClose, mcs.Blockers)
			}

			// 3. Strict Idempotency: Immediate 2nd ReconcileHousehold performs 0 writes
			//    and leaves HouseholdState.Digest byte-identical.
			stateAfterFirst, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after 1st): %v", err)
			}
			inst.resetCounts()
			commit2, err := h.ReconcileHousehold(ctx, req)
			if err != nil {
				t.Fatalf("ReconcileHousehold(2): %v", err)
			}
			if inst.puts.Load() != 0 || inst.deletes.Load() != 0 {
				t.Fatalf("repeat ReconcileHousehold performed writes: puts=%d deletes=%d",
					inst.puts.Load(), inst.deletes.Load())
			}
			if len(commit2.BankTransfersPaired) != 0 || commit2.CrossAccountLinkedCount != 0 ||
				commit2.MerchantRulesApplied != 0 || commit2.ExceptionsOpened != 0 ||
				commit2.ExceptionsUpdated != 0 || commit2.ExceptionsAutoResolved != 0 || commit2.ExceptionsReopened != 0 {
				t.Fatalf("repeat ReconcileHousehold expected 0 mutations, got %+v", commit2)
			}
			stateAfterSecond, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after 2nd): %v", err)
			}
			if stateAfterSecond.Digest != stateAfterFirst.Digest {
				t.Fatalf("repeat ReconcileHousehold changed OverallDigest: first=%s second=%s",
					stateAfterFirst.Digest, stateAfterSecond.Digest)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 3. Cases 4A & 4B: Fail-Closed Transfer Ambiguity & Merchant Rule Conflicts
// ---------------------------------------------------------------------------

func TestReconcileHouseholdCase4AAmbiguousTransfer(t *testing.T) {
	ctx := t.Context()
	h, _ := newReconcileTestStore(t, "memory")

	// Roth IRA with one $500.00 contribution flow on 2026-06-16.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "roth-ira",
			Name:        "Roth IRA",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "roth-ira",
			AsOf:        "2026-06-30",
			Balance:     KnownBalance(USDFromCents(1050000)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID:        "flow-roth-500",
		Date:      "2026-06-16",
		ToAccount: "roth-ira",
		Amount:    USDFromCents(50000),
	}); err != nil {
		t.Fatal(err)
	}

	// Two identical -$500.00 checking debits on 2026-06-15 -> ambiguous!
	if _, err := h.SetOpeningCash(ctx, "2026-05-31", USDFromCents(1000000), ""); err != nil {
		t.Fatal(err)
	}
	for _, fit := range []string{"d1", "d2"} {
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       fit,
			Date:        "2026-06-15",
			Name:        "Vanguard Roth Contribution",
			Cents:       -50000,
		})
	}
	chkClose := USDFromCents(900000)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking",
		Date:        "2026-06-30",
		Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
		BankClose:   &chkClose,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(900000), ""); err != nil {
		t.Fatal(err)
	}

	// Bind A1 sources so coverage is complete (only ambiguity blocks).
	saveTestSourceBinding(t, ctx, h, "agg-4a", "2026-06-01", false, []AccountSourceBinding{
		{
			TargetRef:         "bank:checking",
			ExternalAccountID: "ext-chk",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10, DataSourceDomainBalances: 10},
		},
		{
			TargetRef:         "account:roth-ira",
			ExternalAccountID: "ext-roth",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainHoldings, DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainHoldings: 10, DataSourceDomainBalances: 10},
		},
	}, nil)
	for _, pair := range []struct {
		ref SourceTargetRef
		dom DataSourceDomain
	}{
		{"bank:checking", DataSourceDomainTransactions},
		{"bank:checking", DataSourceDomainBalances},
		{"account:roth-ira", DataSourceDomainHoldings},
		{"account:roth-ira", DataSourceDomainBalances},
	} {
		recordTestCoverage(t, ctx, h, "agg-4a", pair.dom, pair.ref, SyncCoverageStatusComplete,
			"2026-06-01", "2026-06-30", "2026-06-30T23:00:00Z", "2026-06-30")
	}

	req := HouseholdReconciliationRequest{
		Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:   "2026-07-02",
	}
	res, err := h.ReconcileHousehold(ctx, req)
	if err != nil {
		t.Fatalf("ReconcileHousehold: %v", err)
	}
	if res.CrossAccountLinkedCount != 0 {
		t.Fatalf("CrossAccountLinkedCount = %d, want 0", res.CrossAccountLinkedCount)
	}
	if res.AmbiguousMatchCount != 2 {
		t.Fatalf("AmbiguousMatchCount = %d, want 2", res.AmbiguousMatchCount)
	}
	for _, c := range res.CrossAccountMatches {
		if c.Status != CrossAccountMatchStatusAmbiguous {
			t.Fatalf("candidate %+v status = %q, want ambiguous", c, c.Status)
		}
	}
	for _, fit := range []string{"d1", "d2"} {
		p := findBankPostingForTest(t, ctx, h, "checking", fit)
		if p.CrossAccountLink != nil || p.TransferID != "" {
			t.Fatalf("ambiguous posting %s must remain untouched: %+v", fit, p)
		}
	}
	if res.Completeness.Status != CompletenessStatusAmbiguous || res.Completeness.CloseReady {
		t.Fatalf("completeness = (%s, closeReady=%v), want ambiguous/false", res.Completeness.Status, res.Completeness.CloseReady)
	}
	if res.ExceptionsOpened != 1 {
		t.Fatalf("ExceptionsOpened = %d, want 1", res.ExceptionsOpened)
	}
	act := res.ExceptionActions[0]
	if act.Action != ReconciliationExceptionActionOpened || act.Status != ExceptionStatusOpen ||
		!act.CloseBlocking || act.FinancialImpact == nil || act.FinancialImpact.Cents() != 50000 {
		t.Fatalf("unexpected ambiguous_transfer exception action: %+v", act)
	}
	exc, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: act.Fingerprint})
	if err != nil {
		t.Fatalf("GetExceptionState: %v", err)
	}
	if exc.Payload.Financial == nil || exc.Payload.Financial.Category != FinancialExceptionCategoryAmbiguousTransfer ||
		exc.Payload.Financial.FinancialImpact == nil || exc.Payload.Financial.FinancialImpact.Cents() != 50000 {
		t.Fatalf("unexpected persisted ambiguous_transfer exception: %+v", exc.Payload)
	}
}

func TestReconcileHouseholdCase4BMerchantRuleConflict(t *testing.T) {
	ctx := t.Context()
	h, _ := newReconcileTestStore(t, "memory")

	if _, err := h.SetOpeningCash(ctx, "2026-05-31", USDFromCents(1000000), ""); err != nil {
		t.Fatal(err)
	}
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CONF-1",
		Date:        "2026-06-18",
		Name:        "Corner Market Coffee",
		Cents:       -4219,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "CLEAN-1",
		Date:        "2026-06-19",
		Name:        "City Transit Pass",
		Cents:       -2500,
	})
	chkClose := USDFromCents(993281)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking",
		Date:        "2026-06-30",
		Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
		BankClose:   &chkClose,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(993281), ""); err != nil {
		t.Fatal(err)
	}
	saveTestSourceBinding(t, ctx, h, "agg-4b", "2026-06-01", false, []AccountSourceBinding{{
		TargetRef:         "bank:checking",
		ExternalAccountID: "ext-chk",
		BankAccountKind:   BankAccountKindDeposit,
		SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
		DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10, DataSourceDomainBalances: 10},
	}}, nil)
	for _, dom := range []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances} {
		recordTestCoverage(t, ctx, h, "agg-4b", dom, "bank:checking", SyncCoverageStatusComplete,
			"2026-06-01", "2026-06-30", "2026-06-30T23:00:00Z", "2026-06-30")
	}

	// Two competing enabled rules match CONF-1; one clean rule matches CLEAN-1.
	for _, r := range []MerchantRule{
		{ID: "rule-market", PayeeContains: "Market", Category: "groceries", Destination: "checking"},
		{ID: "rule-coffee", PayeeContains: "Coffee", Category: "dining", Destination: "checking"},
		{ID: "rule-transit", PayeeContains: "Transit", Category: "transit", Destination: "checking"},
	} {
		if _, err := h.SaveMerchantRule(ctx, r); err != nil {
			t.Fatalf("SaveMerchantRule(%s): %v", r.ID, err)
		}
	}

	req := HouseholdReconciliationRequest{
		Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:   "2026-07-02",
	}
	res, err := h.ReconcileHousehold(ctx, req)
	if err != nil {
		t.Fatalf("ReconcileHousehold: %v", err)
	}
	if res.MerchantRulesApplied != 1 || res.MerchantRuleConflicts != 1 {
		t.Fatalf("merchant rules = (applied=%d, conflicts=%d), want (1, 1)", res.MerchantRulesApplied, res.MerchantRuleConflicts)
	}
	confPosting := findBankPostingForTest(t, ctx, h, "checking", "CONF-1")
	if len(confPosting.Allocations) != 0 || confPosting.MerchantRuleID != "" {
		t.Fatalf("conflicting posting CONF-1 must remain uncategorized: %+v", confPosting)
	}
	cleanPosting := findBankPostingForTest(t, ctx, h, "checking", "CLEAN-1")
	if cleanPosting.MerchantRuleID != "rule-transit" || len(cleanPosting.Allocations) != 1 || cleanPosting.Allocations[0].Category != "transit" {
		t.Fatalf("CLEAN-1 should be categorized by rule-transit: %+v", cleanPosting)
	}
	if res.Completeness.Status != CompletenessStatusAmbiguous || res.Completeness.CloseReady {
		t.Fatalf("completeness = (%s, closeReady=%v), want ambiguous/false", res.Completeness.Status, res.Completeness.CloseReady)
	}
	if res.ExceptionsOpened != 1 {
		t.Fatalf("ExceptionsOpened = %d, want 1", res.ExceptionsOpened)
	}
	act := res.ExceptionActions[0]
	if act.FinancialImpact == nil || act.FinancialImpact.Cents() != 4219 {
		t.Fatalf("unexpected merchant_rule_conflict action: %+v", act)
	}
	exc, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: act.Fingerprint})
	if err != nil {
		t.Fatalf("GetExceptionState: %v", err)
	}
	if exc.Payload.Financial == nil || exc.Payload.Financial.Category != FinancialExceptionCategoryMerchantRuleConflict {
		t.Fatalf("unexpected persisted merchant_rule_conflict: %+v", exc.Payload)
	}
}

// ---------------------------------------------------------------------------
// 4. Case 5: Full 6-Step C6 ExceptionState Lifecycle & Safety Gates
//    (open rev 1 -> idempotent no-op -> in-place update rev 2 ->
//     preserve snoozed/acknowledged rev 3 -> auto-resolve rev 4 ->
//     re-open rev 5 on regression; manual & other-period exceptions untouched;
//     policy exclusion & missing coverage never auto-resolve)
// ---------------------------------------------------------------------------

func TestReconcileHouseholdCase5ExceptionLifecycle(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, inst := newReconcileTestStore(t, backend)

			// Checking starts with $10,000.00 opening on 2026-06-01, observed closing
			// $10,125.43 on 2026-06-30, and $0.00 postings -> missing $125.43 deposit!
			// Reconcile Budget month 2026-06 so only bank:checking drives the lifecycle.
			if _, err := h.SetOpeningCash(ctx, "2026-05-31", USDFromCents(1000000), ""); err != nil {
				t.Fatal(err)
			}
			if _, err := h.ReconcileMonth(ctx, "2026-06", USDFromCents(1012543), ""); err != nil {
				t.Fatal(err)
			}
			if err := h.db.Update(ctx, func(tx household.Writer) error {
				if err := budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
					Destination: "checking", Date: "2026-05-31", Cents: 1000000,
				}); err != nil {
					return err
				}
				return budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
					Destination: "checking", Date: "2026-06-30", Cents: 1012543,
				})
			}); err != nil {
				t.Fatal(err)
			}
			maxStale14 := 14
			saveTestSourceBinding(t, ctx, h, "agg-c5", "2026-06-01", false, []AccountSourceBinding{{
				TargetRef:         "bank:checking",
				ExternalAccountID: "ext-chk",
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10, DataSourceDomainBalances: 10},
				MaxStaleDays:      &maxStale14,
			}}, nil)
			for _, dom := range []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances} {
				recordTestCoverage(t, ctx, h, "agg-c5", dom, "bank:checking", SyncCoverageStatusComplete,
					"2026-06-01", "2026-06-30", "2026-06-30T23:00:00Z", "2026-06-30")
			}

			// Seed an unrelated manual C6 exception (financial: nil) AND a managed
			// exception for a different period (May 2026) — neither may EVER be touched.
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				EffectiveAt: "2026-06-01",
				Payload: ExceptionState{
					Fingerprint: "manual:beneficiary-check",
					Status:      ExceptionStatusOpen,
					Note:        "Verify primary beneficiary",
					UpdatedBy:   "alex",
				},
			}); err != nil {
				t.Fatal(err)
			}
			otherPeriodFP, err := FormatReconciliationExceptionFingerprint(
				FinancialExceptionCategoryUnreconciledBalance,
				DateRange{From: "2026-05-01", Through: "2026-05-31"},
				[]SourceTargetRef{"bank:checking"},
			)
			if err != nil {
				t.Fatal(err)
			}
			otherImpact := USDFromCents(5000)
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				EffectiveAt: "2026-06-01",
				Payload: ExceptionState{
					Fingerprint: otherPeriodFP,
					Status:      ExceptionStatusOpen,
					UpdatedBy:   FinancialExceptionSourceReconcileHousehold,
					Financial: &FinancialExceptionDetail{
						Category:        FinancialExceptionCategoryUnreconciledBalance,
						Domain:          CompletenessDomainCheckingSavings,
						Severity:        FinancialExceptionSeverityBlocking,
						CloseBlocking:   true,
						FinancialImpact: &otherImpact,
						Period:          DateRange{From: "2026-05-01", Through: "2026-05-31"},
						AffectedTargets: []SourceTargetRef{"bank:checking"},
						EvidenceSummary: "May difference $50.00",
						SourceRule:      FinancialExceptionSourceReconcileHousehold,
					},
				},
			}); err != nil {
				t.Fatal(err)
			}

			june := DateRange{From: "2026-06-01", Through: "2026-06-30"}

			// ---- Step 1: Open recon:unreconciled_balance at rev 1 ($125.43) ----
			step1, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
				Period: june,
				AsOf:   "2026-07-02",
			})
			if err != nil {
				t.Fatalf("Step 1: %v", err)
			}
			if step1.ExceptionsOpened != 1 || len(step1.ExceptionActions) != 1 {
				t.Fatalf("Step 1 actions = %+v", step1.ExceptionActions)
			}
			fp := step1.ExceptionActions[0].Fingerprint
			if !strings.HasPrefix(fp, "recon:unreconciled_balance:2026-06-01_2026-06-30:") {
				t.Fatalf("unexpected fingerprint %q", fp)
			}
			if step1.ExceptionActions[0].Action != ReconciliationExceptionActionOpened ||
				step1.ExceptionActions[0].Status != ExceptionStatusOpen ||
				step1.ExceptionActions[0].Revision != "1" ||
				step1.ExceptionActions[0].FinancialImpact == nil ||
				step1.ExceptionActions[0].FinancialImpact.Cents() != 12543 {
				t.Fatalf("Step 1 action = %+v", step1.ExceptionActions[0])
			}
			if len(step1.Completeness.Findings) != 1 || step1.Completeness.Findings[0].ExceptionStatus != ExceptionStatusOpen {
				t.Fatalf("Step 1 post-sync completeness finding status = %+v", step1.Completeness.Findings)
			}

			// ---- Step 2: Immediate re-run -> rev stays 1, exceptionsUnchanged=1, 0 writes ----
			digestAfter1, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			inst.resetCounts()
			step2, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
				Period: june,
				AsOf:   "2026-07-02",
			})
			if err != nil {
				t.Fatalf("Step 2: %v", err)
			}
			if inst.puts.Load() != 0 || inst.deletes.Load() != 0 {
				t.Fatalf("Step 2 wrote to store: puts=%d deletes=%d", inst.puts.Load(), inst.deletes.Load())
			}
			if step2.ExceptionsUnchanged != 1 || step2.ExceptionsOpened != 0 || step2.ExceptionsUpdated != 0 ||
				step2.ExceptionActions[0].Action != ReconciliationExceptionActionUnchanged ||
				step2.ExceptionActions[0].Revision != "1" {
				t.Fatalf("Step 2 unexpected result: %+v", step2)
			}
			digestAfter2, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if digestAfter2.Digest != digestAfter1.Digest {
				t.Fatalf("Step 2 changed OverallDigest")
			}

			// ---- Step 3: $100.00 deposit arrives -> unexplainedDifference = $25.43 -> rev 2 ----
			seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
				Destination: "checking",
				FITID:       "DEP-100",
				Date:        "2026-06-20",
				Name:        "Partial Deposit",
				Cents:       10000,
			})
			step3, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
				Period: june,
				AsOf:   "2026-07-03",
			})
			if err != nil {
				t.Fatalf("Step 3: %v", err)
			}
			if step3.ExceptionsUpdated != 1 || len(step3.ExceptionActions) != 1 ||
				step3.ExceptionActions[0].Fingerprint != fp ||
				step3.ExceptionActions[0].Action != ReconciliationExceptionActionUpdated ||
				step3.ExceptionActions[0].PreviousRevision != "1" ||
				step3.ExceptionActions[0].Revision != "2" ||
				step3.ExceptionActions[0].FinancialImpact == nil ||
				step3.ExceptionActions[0].FinancialImpact.Cents() != 2543 {
				t.Fatalf("Step 3 action = %+v", step3.ExceptionActions)
			}
			allExcs, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if len(allExcs) != 3 { // manual + May + June (zero duplicates!)
				t.Fatalf("expected 3 total ExceptionStates (zero duplicates), got %d", len(allExcs))
			}

			// ---- Step 4: User snoozes until 2026-07-10 -> rev 3 ----
			rev2Env, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				EffectiveAt:      "2026-07-04",
				ExpectedRevision: rev2Env.Revision,
				Payload: ExceptionState{
					Fingerprint:  fp,
					Status:       ExceptionStatusSnoozed,
					SnoozedUntil: "2026-07-10",
					Note:         "Waiting for remaining $25.43 credit",
					UpdatedBy:    "alex",
					Financial:    rev2Env.Payload.Financial,
				},
			}); err != nil {
				t.Fatalf("SaveExceptionState(snooze): %v", err)
			}

			// At asOf = 2026-07-05 (< 2026-07-10): complete_with_authorized_exceptions,
			// closeReady=true, strictReconciled=false; ReconcileHousehold preserves rev 3 (0 writes).
			inst.resetCounts()
			step4, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
				Period: june,
				AsOf:   "2026-07-05",
			})
			if err != nil {
				t.Fatalf("Step 4: %v", err)
			}
			if inst.puts.Load() != 0 || inst.deletes.Load() != 0 {
				t.Fatalf("Step 4 must not write when preserving snoozed state: puts=%d deletes=%d",
					inst.puts.Load(), inst.deletes.Load())
			}
			if step4.Completeness.Status != CompletenessStatusCompleteWithAuthorizedExceptions ||
				!step4.Completeness.CloseReady || step4.Completeness.StrictReconciled {
				t.Fatalf("Step 4 completeness = (%s, closeReady=%v, strict=%v)",
					step4.Completeness.Status, step4.Completeness.CloseReady, step4.Completeness.StrictReconciled)
			}
			if len(step4.ExceptionActions) != 1 ||
				step4.ExceptionActions[0].Action != ReconciliationExceptionActionPreservedAuthorized ||
				step4.ExceptionActions[0].Status != ExceptionStatusSnoozed ||
				step4.ExceptionActions[0].Revision != "3" {
				t.Fatalf("Step 4 action = %+v", step4.ExceptionActions)
			}

			// At asOf = 2026-07-10 (>= 2026-07-10, expired): reverts to unreconciled, closeReady=false!
			expiredComp, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
				Period: june,
				AsOf:   "2026-07-10",
			})
			if err != nil {
				t.Fatalf("AssessFinancialCompleteness(expired): %v", err)
			}
			if expiredComp.Status != CompletenessStatusUnreconciled || expiredComp.CloseReady {
				t.Fatalf("expired snooze completeness = (%s, closeReady=%v), want unreconciled/false",
					expiredComp.Status, expiredComp.CloseReady)
			}
			// Dry-run preview on expired snooze predicts reopening without mutating rev 3.
			expiredPrev, err := h.PreviewHouseholdReconciliation(ctx, HouseholdReconciliationRequest{
				Period: june,
				AsOf:   "2026-07-10",
			})
			if err != nil {
				t.Fatalf("PreviewHouseholdReconciliation(expired): %v", err)
			}
			if expiredPrev.ExceptionsReopened != 1 || len(expiredPrev.ExceptionActions) != 1 ||
				expiredPrev.ExceptionActions[0].Action != ReconciliationExceptionActionReopened ||
				expiredPrev.ExceptionActions[0].PreviousStatus != ExceptionStatusSnoozed ||
				expiredPrev.ExceptionActions[0].Status != ExceptionStatusOpen ||
				expiredPrev.ExceptionActions[0].Revision != "4" {
				t.Fatalf("expired preview action = %+v", expiredPrev.ExceptionActions)
			}

			// Safety check: Policy exclusion MUST NOT auto-resolve managed exception!
			exclRes, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
				Period:          june,
				AsOf:            "2026-07-05",
				ExcludedTargets: []SourceTargetRef{"bank:checking"},
			})
			if err != nil {
				t.Fatalf("ReconcileHousehold(excluded): %v", err)
			}
			if exclRes.ExceptionsAutoResolved != 0 || len(exclRes.ExceptionActions) != 0 {
				t.Fatalf("policy exclusion must NOT auto-resolve managed exception: %+v", exclRes.ExceptionActions)
			}
			afterExcl, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp})
			if err != nil || afterExcl.Revision != "3" || afterExcl.Payload.Status != ExceptionStatusSnoozed {
				t.Fatalf("exception after policy exclusion = (%+v, err=%v), want rev 3 snoozed", afterExcl, err)
			}

			// ---- Step 5: Remaining $25.43 arrives + bank reconciliation completes at $0.00 -> rev 4 auto-resolved ----
			seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
				Destination: "checking",
				FITID:       "DEP-2543",
				Date:        "2026-06-25",
				Name:        "Remaining Deposit",
				Cents:       2543,
			})
			closeAmt := USDFromCents(1012543)
			if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
				Destination: "checking",
				Date:        "2026-06-30",
				Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(1000000)},
				BankClose:   &closeAmt,
			}); err != nil {
				t.Fatalf("FinishBankReconciliation: %v", err)
			}

			step5, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
				Period: june,
				AsOf:   "2026-07-06",
			})
			if err != nil {
				t.Fatalf("Step 5: %v", err)
			}
			if step5.ExceptionsAutoResolved != 1 || len(step5.ExceptionActions) != 1 ||
				step5.ExceptionActions[0].Fingerprint != fp ||
				step5.ExceptionActions[0].Action != ReconciliationExceptionActionAutoResolved ||
				step5.ExceptionActions[0].PreviousStatus != ExceptionStatusSnoozed ||
				step5.ExceptionActions[0].Status != ExceptionStatusResolved ||
				step5.ExceptionActions[0].PreviousRevision != "3" ||
				step5.ExceptionActions[0].Revision != "4" ||
				step5.ExceptionActions[0].CloseBlocking {
				t.Fatalf("Step 5 action = %+v", step5.ExceptionActions)
			}
			if step5.Completeness.Status != CompletenessStatusCompleteReconciled || !step5.Completeness.StrictReconciled {
				t.Fatalf("Step 5 completeness = (%s, strict=%v), want complete_reconciled/true",
					step5.Completeness.Status, step5.Completeness.StrictReconciled)
			}
			rev4Env, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp})
			if err != nil {
				t.Fatal(err)
			}
			if rev4Env.Revision != "4" || rev4Env.Payload.Status != ExceptionStatusResolved ||
				rev4Env.Payload.SnoozedUntil != "" ||
				rev4Env.Payload.Financial == nil || !rev4Env.Payload.Financial.AutoResolved ||
				rev4Env.Payload.Financial.ResolvedReason == "" {
				t.Fatalf("Step 5 persisted rev 4 = %+v", rev4Env)
			}

			// Verify manual C6 exception & different-period managed exception are 100% UNTOUCHED!
			manualEnv, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: "manual:beneficiary-check"})
			if err != nil || manualEnv.Revision != "1" || manualEnv.Payload.Status != ExceptionStatusOpen || manualEnv.Payload.Financial != nil {
				t.Fatalf("manual exception was unexpectedly altered: (%+v, err=%v)", manualEnv, err)
			}
			otherEnv, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: otherPeriodFP})
			if err != nil || otherEnv.Revision != "1" || otherEnv.Payload.Status != ExceptionStatusOpen {
				t.Fatalf("other-period exception was unexpectedly altered: (%+v, err=%v)", otherEnv, err)
			}

			// Repeat Step 5 immediately -> 0 writes, rev stays 4.
			inst.resetCounts()
			step5Repeat, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
				Period: june,
				AsOf:   "2026-07-06",
			})
			if err != nil {
				t.Fatalf("Step 5 repeat: %v", err)
			}
			if inst.puts.Load() != 0 || inst.deletes.Load() != 0 || len(step5Repeat.ExceptionActions) != 0 {
				t.Fatalf("Step 5 repeat mutated store: puts=%d deletes=%d actions=%+v",
					inst.puts.Load(), inst.deletes.Load(), step5Repeat.ExceptionActions)
			}

			// ---- Step 6: Post-close bank correction introduces $10.00 drift -> re-open SAME fingerprint rev 5 ----
			if err := h.db.Update(ctx, func(tx household.Writer) error {
				plan, err := budget.Records(ctx, tx)
				if err != nil {
					return err
				}
				for _, p := range plan.BankPostings {
					if p.Destination == "checking" && p.FITID == "DEP-100" && !p.Deleted {
						p.Cents = 9000 // -$10.00 post-close register drift
						return budget.SaveBankPosting(ctx, tx, p)
					}
				}
				return errors.New("DEP-100 not found")
			}); err != nil {
				t.Fatal(err)
			}

			step6, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
				Period: june,
				AsOf:   "2026-07-07",
			})
			if err != nil {
				t.Fatalf("Step 6: %v", err)
			}
			if step6.ExceptionsReopened != 1 || len(step6.ExceptionActions) != 1 ||
				step6.ExceptionActions[0].Fingerprint != fp ||
				step6.ExceptionActions[0].Action != ReconciliationExceptionActionReopened ||
				step6.ExceptionActions[0].PreviousStatus != ExceptionStatusResolved ||
				step6.ExceptionActions[0].Status != ExceptionStatusOpen ||
				step6.ExceptionActions[0].PreviousRevision != "4" ||
				step6.ExceptionActions[0].Revision != "5" ||
				step6.ExceptionActions[0].FinancialImpact == nil ||
				step6.ExceptionActions[0].FinancialImpact.Cents() != 1000 {
				t.Fatalf("Step 6 action = %+v", step6.ExceptionActions)
			}
			if step6.Completeness.Status != CompletenessStatusUnreconciled || step6.Completeness.CloseReady {
				t.Fatalf("Step 6 completeness = (%s, closeReady=%v), want unreconciled/false",
					step6.Completeness.Status, step6.Completeness.CloseReady)
			}
			rev5Env, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: fp})
			if err != nil {
				t.Fatal(err)
			}
			if rev5Env.Revision != "5" || rev5Env.Payload.Status != ExceptionStatusOpen ||
				rev5Env.Payload.Financial == nil || rev5Env.Payload.Financial.AutoResolved ||
				rev5Env.Payload.Financial.ResolvedReason != "" ||
				rev5Env.Payload.Financial.FinancialImpact == nil ||
				rev5Env.Payload.Financial.FinancialImpact.Cents() != 1000 {
				t.Fatalf("Step 6 persisted rev 5 = %+v", rev5Env)
			}
		})
	}
}

func TestReconcileHouseholdAutoResolveBlockedByMissingCoverageAndAcknowledgedPreserved(t *testing.T) {
	ctx := t.Context()
	h, inst := newReconcileTestStore(t, "memory")

	// Start with checking unreconciled ($50.00 difference) + bound A1 source.
	if err := h.db.Update(ctx, func(tx household.Writer) error {
		if err := budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
			Destination: "checking", Date: "2026-05-31", Cents: 100000,
		}); err != nil {
			return err
		}
		return budget.SaveBankLedgerBalance(ctx, tx, budget.BankLedgerBalance{
			Destination: "checking", Date: "2026-06-30", Cents: 105000,
		})
	}); err != nil {
		t.Fatal(err)
	}
	saveTestSourceBinding(t, ctx, h, "agg-cov", "2026-06-01", false, []AccountSourceBinding{{
		TargetRef:         "bank:checking",
		ExternalAccountID: "ext-chk",
		BankAccountKind:   BankAccountKindDeposit,
		SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
		DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10, DataSourceDomainBalances: 10},
	}}, nil)
	for _, dom := range []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances} {
		recordTestCoverage(t, ctx, h, "agg-cov", dom, "bank:checking", SyncCoverageStatusComplete,
			"2026-06-01", "2026-06-30", "2026-06-30T23:00:00Z", "2026-06-30")
	}

	june := DateRange{From: "2026-06-01", Through: "2026-06-30"}
	r1, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{Period: june, AsOf: "2026-07-02"})
	if err != nil {
		t.Fatal(err)
	}
	unrecFP := r1.ExceptionActions[0].Fingerprint

	// Acknowledge the exception (rev 2) and verify ReconcileHousehold preserves acknowledged with 0 writes.
	rev1Env, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: unrecFP})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
		EffectiveAt:      "2026-07-02",
		ExpectedRevision: rev1Env.Revision,
		Payload: ExceptionState{
			Fingerprint: unrecFP,
			Status:      ExceptionStatusAcknowledged,
			Note:        "Accepted bank fee variance",
			UpdatedBy:   "alex",
			Financial:   rev1Env.Payload.Financial,
		},
	}); err != nil {
		t.Fatal(err)
	}
	inst.resetCounts()
	rAck, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{Period: june, AsOf: "2026-07-02"})
	if err != nil {
		t.Fatal(err)
	}
	if inst.puts.Load() != 0 || len(rAck.ExceptionActions) != 1 ||
		rAck.ExceptionActions[0].Action != ReconciliationExceptionActionPreservedAuthorized ||
		rAck.ExceptionActions[0].Status != ExceptionStatusAcknowledged ||
		rAck.ExceptionActions[0].Revision != "2" {
		t.Fatalf("expected preserved_authorized acknowledged with 0 writes: puts=%d actions=%+v",
			inst.puts.Load(), rAck.ExceptionActions)
	}

	// Now fix the bank balance ($50 deposit + finish reconciliation) BUT pause the
	// A1 DataSource so bank:checking becomes missing_coverage -> unrecFP MUST NOT auto-resolve!
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking", FITID: "DEP-50", Date: "2026-06-20", Name: "Deposit", Cents: 5000,
	})
	closeAmt := USDFromCents(105000)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking",
		Date:        "2026-06-30",
		Opening:     &DatedCash{Date: "2026-06-01", Amount: USDFromCents(100000)},
		BankClose:   &closeAmt,
	}); err != nil {
		t.Fatal(err)
	}
	saveTestSourceBinding(t, ctx, h, "agg-cov", "2026-07-03", true, []AccountSourceBinding{{
		TargetRef:         "bank:checking",
		ExternalAccountID: "ext-chk",
		BankAccountKind:   BankAccountKindDeposit,
		SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
		DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10, DataSourceDomainBalances: 10},
	}}, nil)

	rMissing, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{Period: june, AsOf: "2026-07-03"})
	if err != nil {
		t.Fatal(err)
	}
	if rMissing.ExceptionsAutoResolved != 0 {
		t.Fatalf("must NOT auto-resolve when target has missing_coverage: %+v", rMissing.ExceptionActions)
	}
	stillAck, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: unrecFP})
	if err != nil || stillAck.Revision != "2" || stillAck.Payload.Status != ExceptionStatusAcknowledged {
		t.Fatalf("unrecFP should stay rev 2 acknowledged while missing_coverage: (%+v, err=%v)", stillAck, err)
	}
}

// ---------------------------------------------------------------------------
// 5. Case 6B: Closed-Month Immutability Protection
// ---------------------------------------------------------------------------

func TestReconcileHouseholdCase6BClosedMonthProtection(t *testing.T) {
	ctx := t.Context()
	h, inst := newReconcileTestStore(t, "sqlite")

	// Seed May 2026 household state with:
	// - Budget opening cash & May reconciled
	// - Unlinked unambiguous bank transfer pair in May (checking -$300 -> savings +$300)
	// - Uncategorized grocery purchase in May matching an enabled merchant rule
	// - Complete bank reconciliations & A1 sync coverage for May
	if _, err := h.SetOpeningCash(ctx, "2026-04-30", USDFromCents(500000), ""); err != nil {
		t.Fatal(err)
	}
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking", FITID: "MAY-XFER-D", Date: "2026-05-10", Name: "Transfer to Savings", Cents: -30000,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "savings", FITID: "MAY-XFER-C", Date: "2026-05-11", Name: "Transfer from Checking", Cents: 30000,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking", FITID: "MAY-GROC", Date: "2026-05-15", Name: "Whole Foods Market", Cents: -12000,
	})
	chkClose := USDFromCents(458000)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking",
		Date:        "2026-05-31",
		Opening:     &DatedCash{Date: "2026-05-01", Amount: USDFromCents(500000)},
		BankClose:   &chkClose,
	}); err != nil {
		t.Fatal(err)
	}
	savClose := USDFromCents(130000)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "savings",
		Date:        "2026-05-31",
		Opening:     &DatedCash{Date: "2026-05-01", Amount: USDFromCents(100000)},
		BankClose:   &savClose,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(458000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveMerchantRule(ctx, MerchantRule{
		ID:            "rule-may-groceries",
		PayeeContains: "Whole Foods",
		Category:      "groceries",
		Destination:   "checking",
	}); err != nil {
		t.Fatal(err)
	}
	saveTestSourceBinding(t, ctx, h, "agg-may", "2026-05-01", false, []AccountSourceBinding{
		{
			TargetRef:         "bank:checking",
			ExternalAccountID: "ext-chk",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10, DataSourceDomainBalances: 10},
		},
		{
			TargetRef:         "bank:savings",
			ExternalAccountID: "ext-sav",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10, DataSourceDomainBalances: 10},
		},
	}, nil)
	for _, ref := range []SourceTargetRef{"bank:checking", "bank:savings"} {
		for _, dom := range []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances} {
			recordTestCoverage(t, ctx, h, "agg-may", dom, ref, SyncCoverageStatusComplete,
				"2026-05-01", "2026-06-30", "2026-06-30T23:00:00Z", "2026-06-30")
		}
	}

	// Close 2026-05 via C7 CloseMonth.
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month: "2026-05",
		AsOf:  "2026-07-02",
	}); err != nil {
		t.Fatalf("CloseMonth(2026-05): %v", err)
	}
	statusBefore, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-05", AsOf: "2026-07-02"})
	if err != nil {
		t.Fatal(err)
	}
	if statusBefore.Status != MonthlyCloseStatusClosed || statusBefore.ChangedSinceClose {
		t.Fatalf("expected closed/unchanged before reconcile: %+v", statusBefore)
	}

	// Run ReconcileHousehold over closed 2026-05 -> must protect 2026-05 with 0 mutations.
	inst.resetCounts()
	res, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
		Period: DateRange{From: "2026-05-01", Through: "2026-05-31"},
		AsOf:   "2026-07-02",
	})
	if err != nil {
		t.Fatalf("ReconcileHousehold(2026-05): %v", err)
	}
	if inst.puts.Load() != 0 || inst.deletes.Load() != 0 {
		t.Fatalf("closed-month reconcile performed writes: puts=%d deletes=%d", inst.puts.Load(), inst.deletes.Load())
	}
	if !slices.Equal(res.ClosedMonthsProtected, []string{"2026-05"}) {
		t.Fatalf("ClosedMonthsProtected = %v, want [2026-05]", res.ClosedMonthsProtected)
	}
	if len(res.BankTransfersPaired) != 0 || res.CrossAccountLinkedCount != 0 || res.MerchantRulesApplied != 0 {
		t.Fatalf("closed month must have 0 transfer/rule mutations: paired=%d linked=%d rules=%d",
			len(res.BankTransfersPaired), res.CrossAccountLinkedCount, res.MerchantRulesApplied)
	}
	// Verify postings remain untouched.
	if p := findBankPostingForTest(t, ctx, h, "checking", "MAY-XFER-D"); p.TransferID != "" {
		t.Fatalf("MAY-XFER-D was unexpectedly paired: %+v", p)
	}
	if p := findBankPostingForTest(t, ctx, h, "checking", "MAY-GROC"); p.MerchantRuleID != "" || len(p.Allocations) != 0 {
		t.Fatalf("MAY-GROC was unexpectedly categorized: %+v", p)
	}

	// Verify MonthlyCloseStatus("2026-05").ChangedSinceClose remains false!
	statusAfter, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-05", AsOf: "2026-07-02"})
	if err != nil {
		t.Fatal(err)
	}
	if statusAfter.ChangedSinceClose {
		t.Fatalf("MonthlyCloseStatus(2026-05).ChangedSinceClose flipped true! changedDomains=%v", statusAfter.ChangedDomainsSinceClose)
	}

	// Also verify cross-period transfer whose debit leg is in closed 2026-05 and
	// credit leg is in open 2026-06 is skipped and reports 2026-05 protected.
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking", FITID: "CROSS-MAY-D", Date: "2026-05-31", Name: "Late May Xfer", Cents: -20000,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "savings", FITID: "CROSS-JUN-C", Date: "2026-06-01", Name: "Early June Xfer", Cents: 20000,
	})
	junRes, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
		Period:         DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:           "2026-07-02",
		SyncExceptions: reconcileBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("ReconcileHousehold(2026-06 cross-period): %v", err)
	}
	if !slices.Equal(junRes.ClosedMonthsProtected, []string{"2026-05"}) {
		t.Fatalf("cross-period ClosedMonthsProtected = %v, want [2026-05]", junRes.ClosedMonthsProtected)
	}
	if len(junRes.BankTransfersPaired) != 0 {
		t.Fatalf("cross-period transfer touching closed 2026-05 must not pair: %+v", junRes.BankTransfersPaired)
	}
}

// ---------------------------------------------------------------------------
// 6. Atomic Rollback on Invalid Provenance & Mid-Transaction Write Failure,
//    plus Provenance Stamping & Stage Toggles
// ---------------------------------------------------------------------------

func TestReconcileHouseholdAtomicRollbackAndProvenance(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, inst := newReconcileTestStore(t, backend)

			// Seed active entity + active doc + archived entity + archived doc, plus
			// pending unambiguous transfer, merchant rule, and unreconciled exception.
			if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				EffectiveAt: "2026-01-01",
				Payload:     HouseholdEntity{ID: "alex", DisplayName: "Alex Rivera", Kind: HouseholdEntityPerson},
			}); err != nil {
				t.Fatal(err)
			}
			archEnt, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
				EffectiveAt: "2026-01-01",
				Payload:     HouseholdEntity{ID: "former-advisor", DisplayName: "Former Advisor", Kind: HouseholdEntityPerson},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, ArchiveHouseholdEntityRequest{
				ID: "former-advisor", EffectiveAt: "2026-05-01", ExpectedRevision: archEnt.Revision,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				EffectiveAt: "2026-06-01",
				Payload: DocumentRef{
					ID:            "doc-june-stmt",
					Kind:          DocumentKindStatement,
					Title:         "June Statement",
					URI:           "file:///vault/june-statement.pdf",
					SHA256:        strings.Repeat("a", 64),
					EffectiveDate: "2026-06-30",
					LinkedRefs:    []AssetRef{},
				},
			}); err != nil {
				t.Fatal(err)
			}
			archDoc, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
				EffectiveAt: "2026-01-01",
				Payload: DocumentRef{
					ID:            "doc-archived",
					Kind:          DocumentKindStatement,
					Title:         "Archived Doc",
					URI:           "file:///vault/old.pdf",
					SHA256:        strings.Repeat("b", 64),
					EffectiveDate: "2026-01-31",
					LinkedRefs:    []AssetRef{},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveDocumentRef(ctx, ArchiveDocumentRefRequest{
				ID: "doc-archived", EffectiveAt: "2026-05-01", ExpectedRevision: archDoc.Revision,
			}); err != nil {
				t.Fatal(err)
			}

			seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
				Destination: "checking", FITID: "RB-XFER-D", Date: "2026-06-10", Name: "To Savings", Cents: -10000,
			})
			seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
				Destination: "savings", FITID: "RB-XFER-C", Date: "2026-06-11", Name: "From Checking", Cents: 10000,
			})
			seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
				Destination: "checking", FITID: "RB-GROC", Date: "2026-06-12", Name: "Whole Foods", Cents: -5000,
			})
			if _, err := h.SaveMerchantRule(ctx, MerchantRule{
				ID: "rule-rb", PayeeContains: "Whole Foods", Category: "groceries", Destination: "checking",
			}); err != nil {
				t.Fatal(err)
			}

			beforeState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			june := DateRange{From: "2026-06-01", Through: "2026-06-30"}

			// 1. Invalid provenance refs must fail atomically with zero writes in both
			//    PreviewHouseholdReconciliation and ReconcileHousehold.
			badProvenanceCases := []struct {
				name    string
				actor   string
				doc     string
				wantPtr string
			}{
				{"missing actorEntityId", "no-such-entity", "", "/actorEntityId"},
				{"archived actorEntityId", "former-advisor", "", "/actorEntityId"},
				{"missing sourceDocId", "", "no-such-doc", "/sourceDocId"},
				{"archived sourceDocId", "", "doc-archived", "/sourceDocId"},
			}
			for _, tc := range badProvenanceCases {
				req := HouseholdReconciliationRequest{
					Period:        june,
					AsOf:          "2026-07-02",
					ActorEntityID: tc.actor,
					SourceDocID:   tc.doc,
				}
				_, prevErr := h.PreviewHouseholdReconciliation(ctx, req)
				if ptr, ok := contractjson.Pointer(prevErr); !errors.Is(prevErr, ErrInvalidInput) || !ok || ptr != tc.wantPtr {
					t.Fatalf("preview %s: err = %v (ptr=%q ok=%v), want ErrInvalidInput with %s", tc.name, prevErr, ptr, ok, tc.wantPtr)
				}
				inst.resetCounts()
				_, comErr := h.ReconcileHousehold(ctx, req)
				if ptr, ok := contractjson.Pointer(comErr); !errors.Is(comErr, ErrInvalidInput) || !ok || ptr != tc.wantPtr {
					t.Fatalf("commit %s: err = %v (ptr=%q ok=%v), want ErrInvalidInput with %s", tc.name, comErr, ptr, ok, tc.wantPtr)
				}
				if inst.puts.Load() != 0 || inst.deletes.Load() != 0 {
					t.Fatalf("%s left partial writes: puts=%d deletes=%d", tc.name, inst.puts.Load(), inst.deletes.Load())
				}
			}

			// 2. Mid-transaction storage error during Stage (e) must roll back Stage (b)
			//    transfer pairing and Stage (c) merchant rule mutations completely!
			injectedErr := errors.New("injected Stage (e) exceptionstate write failure")
			inst.armFailPut(exceptionStateCurrentCollection, injectedErr)
			_, err = h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
				Period:        june,
				AsOf:          "2026-07-02",
				ActorEntityID: "alex",
				SourceDocID:   "doc-june-stmt",
				ProposalID:    "prop-recon-1",
			})
			inst.disarmFailPut()
			if !errors.Is(err, injectedErr) {
				t.Fatalf("expected injected error, got %v", err)
			}
			afterRollback, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if afterRollback.Digest != beforeState.Digest {
				t.Fatalf("mid-transaction rollback failed: before=%s after=%s",
					beforeState.Digest, afterRollback.Digest)
			}
			if p := findBankPostingForTest(t, ctx, h, "checking", "RB-XFER-D"); p.TransferID != "" {
				t.Fatalf("RB-XFER-D transfer was not rolled back: %+v", p)
			}
			if p := findBankPostingForTest(t, ctx, h, "checking", "RB-GROC"); p.MerchantRuleID != "" {
				t.Fatalf("RB-GROC merchant rule was not rolled back: %+v", p)
			}

			// 3. Valid provenance succeeds and stamps actorEntityId/sourceDocId/proposalId
			//    onto persisted C6 ExceptionState envelopes.
			okRes, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
				Period:        june,
				AsOf:          "2026-07-02",
				ActorEntityID: "alex",
				SourceDocID:   "doc-june-stmt",
				ProposalID:    "prop-recon-1",
			})
			if err != nil {
				t.Fatalf("ReconcileHousehold(valid provenance): %v", err)
			}
			if len(okRes.BankTransfersPaired) != 1 || okRes.MerchantRulesApplied != 1 || okRes.ExceptionsOpened == 0 {
				t.Fatalf("unexpected okRes: paired=%d rules=%d opened=%d",
					len(okRes.BankTransfersPaired), okRes.MerchantRulesApplied, okRes.ExceptionsOpened)
			}
			excEnv, err := h.GetExceptionState(ctx, GetExceptionStateRequest{Fingerprint: okRes.ExceptionActions[0].Fingerprint})
			if err != nil {
				t.Fatal(err)
			}
			if excEnv.ActorEntityID != "alex" || excEnv.SourceDocID != "doc-june-stmt" ||
				excEnv.ProposalID != "prop-recon-1" || excEnv.Payload.UpdatedBy != "alex" {
				t.Fatalf("provenance not stamped on ExceptionState: %+v", excEnv)
			}
		})
	}
}

func TestReconcileHouseholdStageTogglesAndScopeExclusions(t *testing.T) {
	ctx := t.Context()
	h, _ := newReconcileTestStore(t, "memory")

	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking", FITID: "TG-D", Date: "2026-06-10", Name: "To Savings", Cents: -10000,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "savings", FITID: "TG-C", Date: "2026-06-11", Name: "From Checking", Cents: 10000,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking", FITID: "TG-GROC", Date: "2026-06-12", Name: "Whole Foods", Cents: -5000,
	})
	if _, err := h.SaveMerchantRule(ctx, MerchantRule{
		ID: "rule-tg", PayeeContains: "Whole Foods", Category: "groceries", Destination: "checking",
	}); err != nil {
		t.Fatal(err)
	}

	june := DateRange{From: "2026-06-01", Through: "2026-06-30"}

	// Disabling all 3 stages performs zero mutations.
	noopRes, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
		Period:               june,
		AsOf:                 "2026-07-02",
		ApplyTransferPairing: reconcileBoolPtr(false),
		ApplyMerchantRules:   reconcileBoolPtr(false),
		SyncExceptions:       reconcileBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("ReconcileHousehold(all false): %v", err)
	}
	if len(noopRes.BankTransfersPaired) != 0 || noopRes.MerchantRulesApplied != 0 || len(noopRes.ExceptionActions) != 0 {
		t.Fatalf("expected 0 actions with all toggles disabled: %+v", noopRes)
	}
	if p := findBankPostingForTest(t, ctx, h, "checking", "TG-D"); p.TransferID != "" {
		t.Fatalf("TG-D paired despite applyTransferPairing=false")
	}
	if p := findBankPostingForTest(t, ctx, h, "checking", "TG-GROC"); p.MerchantRuleID != "" {
		t.Fatalf("TG-GROC categorized despite applyMerchantRules=false")
	}

	// Excluding bank:checking must prevent mutating bank:checking postings/transfers.
	exclRes, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
		Period:          june,
		AsOf:            "2026-07-02",
		ExcludedTargets: []SourceTargetRef{"bank:checking"},
		SyncExceptions:  reconcileBoolPtr(false),
	})
	if err != nil {
		t.Fatalf("ReconcileHousehold(excluded checking): %v", err)
	}
	if len(exclRes.BankTransfersPaired) != 0 || exclRes.MerchantRulesApplied != 0 {
		t.Fatalf("excluded bank:checking must not be mutated: paired=%d rules=%d",
			len(exclRes.BankTransfersPaired), exclRes.MerchantRulesApplied)
	}
}

// ---------------------------------------------------------------------------
// 7. Concurrent Preview & Reconcile Race Safety
// ---------------------------------------------------------------------------

func TestReconcileHouseholdConcurrentAccess(t *testing.T) {
	ctx := t.Context()
	h, _ := newReconcileTestStore(t, "memory")
	seedCase1WholeHousehold(t, ctx, h, case1FixtureOptions{})
	clearPostingAllocationsForTest(t, ctx, h, "checking", "CHK-GROC-1")
	if _, err := h.SaveMerchantRule(ctx, MerchantRule{
		ID:            "rule-race-groc",
		PayeeContains: "Whole Foods",
		Category:      "groceries",
		Destination:   "checking",
	}); err != nil {
		t.Fatal(err)
	}

	req := HouseholdReconciliationRequest{
		Period: DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:   "2026-07-02",
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 12)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := h.PreviewHouseholdReconciliation(ctx, req); err != nil {
				errCh <- err
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := h.ReconcileHousehold(ctx, req); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent error: %v", err)
	}

	// Verify post-concurrency state is strictly complete_reconciled and storage clean.
	finalRes, err := h.ReconcileHousehold(ctx, req)
	if err != nil {
		t.Fatalf("final ReconcileHousehold: %v", err)
	}
	if finalRes.Completeness.Status != CompletenessStatusCompleteReconciled ||
		len(finalRes.BankTransfersPaired) != 0 || finalRes.CrossAccountLinkedCount != 0 ||
		finalRes.MerchantRulesApplied != 0 {
		t.Fatalf("unexpected post-concurrency state: %+v", finalRes)
	}
}
