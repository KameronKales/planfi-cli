package planning

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func openIngestTestHousehold(t *testing.T, useSQLite bool) (*Household, household.Store) {
	t.Helper()
	if useSQLite {
		requireSQLite(t)
		dbPath := filepath.Join(t.TempDir(), "ingest-test.sqlite")
		h, err := Open(t.Context(), dbPath)
		if err != nil {
			t.Fatalf("Open sqlite household: %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h, h.db
	}
	store := memory.New()
	h, err := WithStore(store)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h, store
}

func saveIngestTestSource(
	t *testing.T,
	h *Household,
	id string,
	kind DataSourceKind,
	policy ValuationPolicy,
	domains []DataSourceDomain,
	bindings []AccountSourceBinding,
) VersionedEnvelope[DataSource] {
	t.Helper()
	env, err := h.SaveDataSource(t.Context(), SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: DataSource{
			ID:               id,
			Name:             "Test Source " + id,
			Kind:             kind,
			ProviderLabel:    id + "-adapter",
			SupportedDomains: domains,
			ValuationPolicy:  policy,
			Bindings:         bindings,
		},
	})
	if err != nil {
		t.Fatalf("SaveDataSource(%s): %v", id, err)
	}
	return env
}

func saveIngestTestDocRef(t *testing.T, h *Household, docID string) {
	t.Helper()
	if _, err := h.SaveDocumentRef(t.Context(), SaveDocumentRefRequest{
		EffectiveAt: "2026-06-01",
		Payload: DocumentRef{
			ID:            docID,
			Title:         "Test Statement " + docID,
			Kind:          DocumentKindStatement,
			URI:           "file:///statements/" + docID + ".pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2026-06-01",
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(%s): %v", docID, err)
	}
}

func readBudgetPlanForTest(t *testing.T, ctx context.Context, store household.Store) budget.Plan {
	t.Helper()
	var plan budget.Plan
	if err := store.View(ctx, func(tx household.Reader) error {
		var err error
		plan, err = budget.Records(ctx, tx)
		return err
	}); err != nil {
		t.Fatalf("budget.Records: %v", err)
	}
	return plan
}

func readPendingSummaryForTest(t *testing.T, ctx context.Context, store household.Store, target SourceTargetRef, domain DataSourceDomain) (int, USD) {
	t.Helper()
	var count int
	var net USD
	if err := store.View(ctx, func(tx household.Reader) error {
		var err error
		count, net, err = summarizePendingSourceRecordsTx(tx, target, domain)
		return err
	}); err != nil {
		t.Fatalf("summarizePendingSourceRecordsTx: %v", err)
	}
	return count, net
}

func verifyStoreIntegrityForTest(t *testing.T, ctx context.Context, store household.Store) {
	t.Helper()
	if err := store.View(ctx, func(tx household.Reader) error {
		_, issues, err := storage.VerifyReader(tx, storage.Version)
		if err != nil {
			return err
		}
		if len(issues) > 0 {
			return fmt.Errorf("storage.VerifyReader found %d issues: %+v", len(issues), issues)
		}
		return nil
	}); err != nil {
		t.Fatalf("VerifyReader failed: %v", err)
	}
}

func depositOFXStatement(bankID, acctID, fitID, dateYYYYMMDD, amount, name string) string {
	trnType := "CREDIT"
	if strings.HasPrefix(strings.TrimSpace(amount), "-") {
		trnType = "DEBIT"
	}
	return fmt.Sprintf(
		"OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n"+
			"<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD"+
			"<BANKACCTFROM><BANKID>%s<ACCTID>%s<ACCTTYPE>CHECKING</BANKACCTFROM>"+
			"<BANKTRANLIST>"+
			"<STMTTRN><TRNTYPE>%s<DTPOSTED>%s<TRNAMT>%s<FITID>%s<NAME>%s</STMTTRN>"+
			"</BANKTRANLIST>"+
			"</STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>",
		bankID, acctID, trnType, dateYYYYMMDD, amount, fitID, name,
	)
}

func creditCardOFXStatement(acctID, fitID, dateYYYYMMDD, amount, name string) string {
	return fmt.Sprintf(
		"OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n"+
			"<OFX><CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS><CURDEF>USD"+
			"<CCACCTFROM><ACCTID>%s</ACCTID></CCACCTFROM>"+
			"<BANKTRANLIST>"+
			"<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>%s<TRNAMT>%s<FITID>%s<NAME>%s</STMTTRN>"+
			"</BANKTRANLIST>"+
			"</CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>",
		acctID, dateYYYYMMDD, amount, fitID, name,
	)
}

func TestPendingToPostedFinancialCase1AAndStrictSegregation(t *testing.T) {
	ctx := t.Context()
	h, store := openIngestTestHousehold(t, true)

	// Reconciled opening $2,000.00 on 2026-06-01 for bank:checking-1:
	// seed a pre-period opening deposit on 2026-05-31 and reconcile to $2,000.00 on 2026-06-01.
	opening := USDFromCents(200000)
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", opening, ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	openingOFX := depositOFXStatement("CHASE-OFX", "CHK-0001", "OPEN-20260531", "20260531", "2000.00", "OPENING DEPOSIT")
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "CHASE-OFX",
		AccountID:   "CHK-0001",
		Destination: "checking-1",
		Statement:   openingOFX,
	}); err != nil {
		t.Fatalf("ImportBankStatement(opening): %v", err)
	}
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking-1",
		Date:        "2026-06-01",
		Opening:     &DatedCash{Date: "2026-05-31", Amount: USDFromCents(0)},
		BankClose:   &opening,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation(opening): %v", err)
	}

	saveIngestTestDocRef(t, h, "doc-june-feed")
	saveIngestTestSource(t, h, "chase-agg", DataSourceKindAggregator, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
		[]AccountSourceBinding{{
			TargetRef:         "bank:checking-1",
			ExternalAccountID: "agg-chk-1",
			BankAccountKind:   BankAccountKindDeposit,
			BankID:            "CHASE-AGG",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
			DomainAuthority: map[DataSourceDomain]int{
				DataSourceDomainTransactions: 20,
				DataSourceDomainBalances:     20,
			},
		}},
	)

	// Capture baseline settled surfaces BEFORE pending ingestion.
	beforeMonth, err := h.MonthlyBudget(ctx, "2026-06")
	if err != nil {
		t.Fatalf("MonthlyBudget(before): %v", err)
	}
	beforeRecon, err := h.PreviewBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking-1",
		Date:        "2026-06-30",
	})
	if err != nil {
		t.Fatalf("PreviewBankReconciliation(before): %v", err)
	}
	beforeSpend, err := h.CategorySpending(ctx, CategorySpendingRequest{Month: "2026-06"})
	if err != nil {
		t.Fatalf("CategorySpending(before): %v", err)
	}
	beforeBridge, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate: "2026-06-01",
		ToDate:   "2026-06-30",
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(before): %v", err)
	}

	// Batch 1 (2026-06-10): pending ext-pend-1 -$50.00 (BISTRO ALPHA) + pending ext-pend-2 -$250.00 (GRAND HOTEL HOLD).
	batch1 := IngestNormalizedBatchRequest{
		SourceID:    "chase-agg",
		ImportedAt:  "2026-06-10T12:05:00Z",
		EffectiveAt: "2026-06-10",
		SourceDocID: "doc-june-feed",
		BankTransactions: []NormalizedBankTransaction{
			{
				ExternalRecordID: "ext-pend-1",
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStatePending,
				EffectiveDate:    "2026-06-10",
				AuthorizedDate:   "2026-06-10",
				Amount:           USDFromCents(-5000),
				Payee:            "BISTRO ALPHA",
				BankKind:         "POS",
				ObservedAt:       "2026-06-10T12:00:00Z",
			},
			{
				ExternalRecordID: "ext-pend-2",
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStatePending,
				EffectiveDate:    "2026-06-10",
				AuthorizedDate:   "2026-06-10",
				Amount:           USDFromCents(-25000),
				Payee:            "GRAND HOTEL HOLD",
				BankKind:         "POS",
				ObservedAt:       "2026-06-10T12:00:00Z",
			},
		},
	}
	res1, err := h.IngestNormalizedBatch(ctx, batch1)
	if err != nil {
		t.Fatalf("Batch 1 failed: %v", err)
	}
	if !res1.Ready || !res1.Applied || res1.PendingCount != 2 || res1.AppliedCount != 0 || res1.ConflictCount != 0 {
		t.Fatalf("unexpected Batch 1 result: %+v", res1)
	}

	// Strict pending segregation proof across ALL settled ledgers and reports.
	planAfter1 := readBudgetPlanForTest(t, ctx, store)
	if len(planAfter1.BankPostings) != 1 {
		t.Fatalf("expected only the 1 pre-existing reconciled opening BankPosting after pending Batch 1, got %d", len(planAfter1.BankPostings))
	}
	pendCount1, pendNet1 := readPendingSummaryForTest(t, ctx, store, "bank:checking-1", DataSourceDomainTransactions)
	if pendCount1 != 2 || pendNet1.Cents() != -30000 {
		t.Fatalf("pending summary after Batch 1 = (%d, %s), want (2, -300.00)", pendCount1, pendNet1)
	}

	afterMonth1, err := h.MonthlyBudget(ctx, "2026-06")
	if err != nil {
		t.Fatalf("MonthlyBudget(after1): %v", err)
	}
	if !reflect.DeepEqual(beforeMonth, afterMonth1) {
		t.Fatalf("pending transactions mutated BudgetMonth:\nbefore=%+v\nafter =%+v", beforeMonth, afterMonth1)
	}
	if closing, ok := afterMonth1.Closing.Value(); !ok || closing.Cents() != 200000 {
		t.Fatalf("expected settled closing cash $2,000.00 after Batch 1, got (%s, %v)", closing, ok)
	}
	afterRecon1, err := h.PreviewBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking-1",
		Date:        "2026-06-30",
	})
	if err != nil {
		t.Fatalf("PreviewBankReconciliation(after1): %v", err)
	}
	if !reflect.DeepEqual(beforeRecon, afterRecon1) {
		t.Fatalf("pending transactions mutated BankReconciliation:\nbefore=%+v\nafter =%+v", beforeRecon, afterRecon1)
	}
	afterSpend1, err := h.CategorySpending(ctx, CategorySpendingRequest{Month: "2026-06"})
	if err != nil {
		t.Fatalf("CategorySpending(after1): %v", err)
	}
	if !reflect.DeepEqual(beforeSpend, afterSpend1) {
		t.Fatalf("pending transactions mutated CategorySpending:\nbefore=%+v\nafter =%+v", beforeSpend, afterSpend1)
	}
	afterBridge1, err := h.NetWorthBridge(ctx, NetWorthBridgeRequest{
		FromDate: "2026-06-01",
		ToDate:   "2026-06-30",
	})
	if err != nil {
		t.Fatalf("NetWorthBridge(after1): %v", err)
	}
	if !reflect.DeepEqual(beforeBridge, afterBridge1) {
		t.Fatalf("pending transactions mutated NetWorthBridge:\nbefore=%+v\nafter =%+v", beforeBridge, afterBridge1)
	}

	// Batch 2 (2026-06-11): exact replay with newer observedAt/importedAt -> 100% idempotent.
	batch2 := batch1
	batch2.ImportedAt = "2026-06-11T12:05:00Z"
	batch2.EffectiveAt = "2026-06-11"
	batch2.BankTransactions = []NormalizedBankTransaction{
		batch1.BankTransactions[0],
		batch1.BankTransactions[1],
	}
	batch2.BankTransactions[0].ObservedAt = "2026-06-11T12:00:00Z"
	batch2.BankTransactions[1].ObservedAt = "2026-06-11T12:00:00Z"

	res2, err := h.IngestNormalizedBatch(ctx, batch2)
	if err != nil {
		t.Fatalf("Batch 2 replay failed: %v", err)
	}
	if !res2.Ready || !res2.Applied || res2.DuplicateCount != 2 || res2.AppliedCount != 0 || res2.PendingCount != 0 {
		t.Fatalf("unexpected Batch 2 replay result: %+v", res2)
	}
	pendCount2, pendNet2 := readPendingSummaryForTest(t, ctx, store, "bank:checking-1", DataSourceDomainTransactions)
	if pendCount2 != 2 || pendNet2.Cents() != -30000 {
		t.Fatalf("pending summary after Batch 2 = (%d, %s), want (2, -300.00)", pendCount2, pendNet2)
	}

	// Batch 3 (2026-06-12): posted ext-post-1 replacing ext-pend-1 at -$61.25 (with tip) + expired ext-pend-2.
	batch3 := IngestNormalizedBatchRequest{
		SourceID:    "chase-agg",
		ImportedAt:  "2026-06-12T14:05:00Z",
		EffectiveAt: "2026-06-12",
		SourceDocID: "doc-june-feed",
		BankTransactions: []NormalizedBankTransaction{
			{
				ExternalRecordID:          "ext-post-1",
				TargetRef:                 "bank:checking-1",
				Status:                    SourceRecordStatePosted,
				ReplacesPendingExternalID: "ext-pend-1",
				EffectiveDate:             "2026-06-12",
				AuthorizedDate:            "2026-06-10",
				Amount:                    USDFromCents(-6125),
				Payee:                     "BISTRO ALPHA",
				BankKind:                  "POS",
				ObservedAt:                "2026-06-12T14:00:00Z",
			},
			{
				ExternalRecordID: "ext-pend-2",
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStateExpired,
				EffectiveDate:    "2026-06-12",
				Amount:           USDFromCents(-25000),
				Payee:            "GRAND HOTEL HOLD",
				ObservedAt:       "2026-06-12T14:00:00Z",
			},
		},
	}
	res3, err := h.IngestNormalizedBatch(ctx, batch3)
	if err != nil {
		t.Fatalf("Batch 3 failed: %v", err)
	}
	if !res3.Ready || !res3.Applied || res3.PromotedCount != 1 || res3.ExpiredCount != 1 || res3.AppliedCount != 0 {
		t.Fatalf("unexpected Batch 3 result: %+v", res3)
	}
	if res3.Items[0].Status != IngestItemStatusPromoted || res3.Items[0].LifecycleState != SourceRecordStatePosted {
		t.Fatalf("unexpected Batch 3 item 0: %+v", res3.Items[0])
	}
	if res3.Items[1].Status != IngestItemStatusExpired || res3.Items[1].LifecycleState != SourceRecordStateExpired {
		t.Fatalf("unexpected Batch 3 item 1: %+v", res3.Items[1])
	}

	// Verify settled cash = $1,938.75 ($2,000.00 - $61.25), pendingCount = 0, pendingNetAmount = $0.00.
	planAfter3 := readBudgetPlanForTest(t, ctx, store)
	if len(planAfter3.BankPostings) != 2 {
		t.Fatalf("expected 2 settled BankPostings (opening + promoted ext-post-1) after Batch 3, got %d", len(planAfter3.BankPostings))
	}
	wantKey := fmt.Sprintf("norm/%x", sha256.Sum256([]byte("chase-agg\x00checking-1\x00ext-post-1")))
	var gotPost budget.BankPosting
	foundNormPost := false
	for _, p := range planAfter3.BankPostings {
		if p.Key == wantKey {
			gotPost = p
			foundNormPost = true
			break
		}
	}
	if !foundNormPost || gotPost.Cents != -6125 || gotPost.SourceID != "chase-agg" ||
		gotPost.ExternalRecordID != "ext-post-1" || gotPost.ObservedAt != "2026-06-12T14:00:00Z" ||
		gotPost.ImportedAt != "2026-06-12T14:05:00Z" || gotPost.SourceDocID != "doc-june-feed" {
		t.Fatalf("unexpected settled BankPosting provenance: found=%v post=%+v (want key %q)", foundNormPost, gotPost, wantKey)
	}
	pendCount3, pendNet3 := readPendingSummaryForTest(t, ctx, store, "bank:checking-1", DataSourceDomainTransactions)
	if pendCount3 != 0 || pendNet3.Cents() != 0 {
		t.Fatalf("pending summary after Batch 3 = (%d, %s), want (0, 0.00)", pendCount3, pendNet3)
	}
	afterMonth3, err := h.MonthlyBudget(ctx, "2026-06")
	if err != nil {
		t.Fatalf("MonthlyBudget(after3): %v", err)
	}
	if closing, ok := afterMonth3.Closing.Value(); !ok || closing.Cents() != 193875 {
		t.Fatalf("settled closing cash after Batch 3 = (%s, %v), want 1938.75", closing, ok)
	}
	afterRecon3, err := h.PreviewBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "checking-1",
		Date:        "2026-06-30",
	})
	if err != nil {
		t.Fatalf("PreviewBankReconciliation(after3): %v", err)
	}
	if calc, ok := afterRecon3.Calculated.Value(); !ok || calc.Cents() != 193875 {
		t.Fatalf("reconciliation calculated cash after Batch 3 = (%s, %v), want 1938.75", calc, ok)
	}

	// Verify C0 SourceRecord lifecycle states and C11-compatible fieldProvenance.
	if err := store.View(ctx, func(tx household.Reader) error {
		_, pend1Env, ok, err := loadSourceRecordByPartsTx(tx, "chase-agg", DataSourceDomainTransactions, "ext-pend-1")
		if err != nil || !ok {
			t.Fatalf("load ext-pend-1: ok=%v err=%v", ok, err)
		}
		if pend1Env.Payload.LifecycleState != SourceRecordStatePromoted || pend1Env.Payload.PromotedToExternalID != "ext-post-1" {
			t.Fatalf("ext-pend-1 not marked promoted: %+v", pend1Env.Payload)
		}
		_, pend2Env, ok, err := loadSourceRecordByPartsTx(tx, "chase-agg", DataSourceDomainTransactions, "ext-pend-2")
		if err != nil || !ok || pend2Env.Payload.LifecycleState != SourceRecordStateExpired {
			t.Fatalf("ext-pend-2 not marked expired: ok=%v env=%+v err=%v", ok, pend2Env, err)
		}
		_, post1Env, ok, err := loadSourceRecordByPartsTx(tx, "chase-agg", DataSourceDomainTransactions, "ext-post-1")
		if err != nil || !ok {
			t.Fatalf("load ext-post-1: ok=%v err=%v", ok, err)
		}
		fpAmt, hasAmt := post1Env.Payload.FieldProvenance["/amount"]
		if !hasAmt || fpAmt.SourceID != "chase-agg" || fpAmt.ExternalRecordID != "ext-post-1" ||
			fpAmt.AuthorityRank != 20 || fpAmt.ValuationPolicy != ValuationPolicyObserved ||
			fpAmt.SourceDocID != "doc-june-feed" {
			t.Fatalf("unexpected C11 fieldProvenance on ext-post-1: %+v", post1Env.Payload.FieldProvenance)
		}
		return nil
	}); err != nil {
		t.Fatalf("view source records: %v", err)
	}

	// Batch 4 (2026-06-13): stale pending replay of ext-pend-1 and ext-pend-2 -> ignored_stale_pending.
	res4, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:   "chase-agg",
		ImportedAt: "2026-06-13T10:00:00Z",
		BankTransactions: []NormalizedBankTransaction{
			{
				ExternalRecordID: "ext-pend-1",
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStatePending,
				EffectiveDate:    "2026-06-10",
				Amount:           USDFromCents(-5000),
				Payee:            "BISTRO ALPHA",
				ObservedAt:       "2026-06-13T09:55:00Z",
			},
			{
				ExternalRecordID: "ext-pend-2",
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStatePending,
				EffectiveDate:    "2026-06-10",
				Amount:           USDFromCents(-25000),
				Payee:            "GRAND HOTEL HOLD",
				ObservedAt:       "2026-06-13T09:55:00Z",
			},
		},
	})
	if err != nil {
		t.Fatalf("Batch 4 stale pending replay failed: %v", err)
	}
	if !res4.Ready || !res4.Applied || res4.IgnoredStaleCount != 2 || res4.AppliedCount != 0 || res4.PendingCount != 0 {
		t.Fatalf("unexpected Batch 4 result: %+v", res4)
	}
	if res4.Items[0].Status != IngestItemStatusIgnoredStalePending || res4.Items[1].Status != IngestItemStatusIgnoredStalePending {
		t.Fatalf("expected ignored_stale_pending for both Batch 4 items: %+v", res4.Items)
	}

	// Batch 5 (2026-06-14): mutating posted ext-post-1 to -$62.00 alongside a valid item -> fail closed + full rollback.
	res5, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:   "chase-agg",
		ImportedAt: "2026-06-14T10:00:00Z",
		BankTransactions: []NormalizedBankTransaction{
			{
				ExternalRecordID: "ext-post-collateral",
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStatePosted,
				EffectiveDate:    "2026-06-14",
				Amount:           USDFromCents(-1000),
				Payee:            "SHOULD ROLL BACK",
				ObservedAt:       "2026-06-14T09:55:00Z",
			},
			{
				ExternalRecordID:          "ext-post-1",
				TargetRef:                 "bank:checking-1",
				Status:                    SourceRecordStatePosted,
				ReplacesPendingExternalID: "ext-pend-1",
				EffectiveDate:             "2026-06-12",
				AuthorizedDate:            "2026-06-10",
				Amount:                    USDFromCents(-6200),
				Payee:                     "BISTRO ALPHA",
				BankKind:                  "POS",
				ObservedAt:                "2026-06-14T09:55:00Z",
			},
		},
	})
	if err != nil {
		t.Fatalf("Batch 5 returned unexpected transport error: %v", err)
	}
	if res5.Ready || res5.Applied || res5.ConflictCount != 1 || res5.AppliedCount != 0 || len(res5.Conflicts) != 1 {
		t.Fatalf("expected Batch 5 fail-closed conflict rollback: %+v", res5)
	}
	c := res5.Conflicts[0]
	if c.Code != IngestConflictMutatedPostedRecord || c.FieldPath != "/amount" ||
		c.ExistingValue != "-61.25" || c.IncomingValue != "-62.00" ||
		c.ExistingSourceID != "chase-agg" || c.IncomingSourceID != "chase-agg" {
		t.Fatalf("unexpected Batch 5 conflict metadata: %+v", c)
	}

	// Verify 100% atomic rollback: settled cash fixed at $1,938.75 and collateral item never written.
	planAfter5 := readBudgetPlanForTest(t, ctx, store)
	if len(planAfter5.BankPostings) != 2 {
		t.Fatalf("Batch 5 rollback failed; BankPostings=%+v", planAfter5.BankPostings)
	}
	for _, p := range planAfter5.BankPostings {
		if p.Key == wantKey && p.Cents != -6125 {
			t.Fatalf("Batch 5 rollback mutated ext-post-1 amount to %d", p.Cents)
		}
	}
	afterMonth5, err := h.MonthlyBudget(ctx, "2026-06")
	if err != nil {
		t.Fatalf("MonthlyBudget(after5): %v", err)
	}
	if closing, ok := afterMonth5.Closing.Value(); !ok || closing.Cents() != 193875 {
		t.Fatalf("settled closing cash after Batch 5 rollback = (%s, %v), want 1938.75", closing, ok)
	}
	if err := store.View(ctx, func(tx household.Reader) error {
		_, _, exists, err := loadSourceRecordByPartsTx(tx, "chase-agg", DataSourceDomainTransactions, "ext-post-collateral")
		if err != nil {
			return err
		}
		if exists {
			t.Fatal("collateral SourceRecord leaked despite batch rollback")
		}
		return nil
	}); err != nil {
		t.Fatalf("check collateral rollback: %v", err)
	}

	verifyStoreIntegrityForTest(t, ctx, store)
}

func TestPendingToPostedFinancialCase1BOutOfOrderAndSameIDPromotion(t *testing.T) {
	ctx := t.Context()

	setupHousehold := func() (*Household, household.Store) {
		h, store := openIngestTestHousehold(t, false)
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(100000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		saveIngestTestSource(t, h, "agg-1", DataSourceKindAggregator, ValuationPolicyObserved,
			[]DataSourceDomain{DataSourceDomainTransactions},
			[]AccountSourceBinding{{
				TargetRef:         "bank:checking-1",
				ExternalAccountID: "acct-1",
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
			}},
		)
		return h, store
	}

	// Household A: Financial Case 1B — posted ext-post-2 arrives BEFORE pending ext-pend-ghost.
	hA, storeA := setupHousehold()
	post2 := NormalizedBankTransaction{
		ExternalRecordID:          "ext-post-2",
		TargetRef:                 "bank:checking-1",
		Status:                    SourceRecordStatePosted,
		ReplacesPendingExternalID: "ext-pend-ghost",
		EffectiveDate:             "2026-06-14",
		Amount:                    USDFromCents(-4210),
		Payee:                     "CORNER MARKET",
		ObservedAt:                "2026-06-14T15:00:00Z",
	}
	pendGhost := NormalizedBankTransaction{
		ExternalRecordID: "ext-pend-ghost",
		TargetRef:        "bank:checking-1",
		Status:           SourceRecordStatePending,
		EffectiveDate:    "2026-06-13",
		Amount:           USDFromCents(-4210),
		Payee:            "CORNER MARKET",
		ObservedAt:       "2026-06-14T16:00:00Z",
	}

	resPost, err := hA.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:         "agg-1",
		ImportedAt:       "2026-06-14T15:01:00Z",
		BankTransactions: []NormalizedBankTransaction{post2},
	})
	if err != nil || !resPost.Ready || !resPost.Applied || resPost.AppliedCount != 1 {
		t.Fatalf("Case 1B posted-first failed: res=%+v err=%v", resPost, err)
	}

	resLatePend, err := hA.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:         "agg-1",
		ImportedAt:       "2026-06-14T16:01:00Z",
		BankTransactions: []NormalizedBankTransaction{pendGhost},
	})
	if err != nil || !resLatePend.Ready || !resLatePend.Applied || resLatePend.IgnoredStaleCount != 1 || resLatePend.PendingCount != 0 {
		t.Fatalf("Case 1B late pending failed: res=%+v err=%v", resLatePend, err)
	}
	if resLatePend.Items[0].Status != IngestItemStatusIgnoredStalePending {
		t.Fatalf("expected ignored_stale_pending, got %q", resLatePend.Items[0].Status)
	}
	// Verify zero new pending SourceRecord was created for ext-pend-ghost.
	if err := storeA.View(ctx, func(tx household.Reader) error {
		_, _, exists, err := loadSourceRecordByPartsTx(tx, "agg-1", DataSourceDomainTransactions, "ext-pend-ghost")
		if err != nil {
			return err
		}
		if exists {
			t.Fatal("late pending ext-pend-ghost should NOT have written a new pending SourceRecord")
		}
		return nil
	}); err != nil {
		t.Fatalf("check ghost absent: %v", err)
	}

	// Household B: opposite order (pending ext-pend-ghost first, then posted ext-post-2).
	hB, storeB := setupHousehold()
	if _, err := hB.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:         "agg-1",
		ImportedAt:       "2026-06-13T16:01:00Z",
		BankTransactions: []NormalizedBankTransaction{pendGhost},
	}); err != nil {
		t.Fatalf("Household B pending failed: %v", err)
	}
	resBPost, err := hB.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:         "agg-1",
		ImportedAt:       "2026-06-14T15:01:00Z",
		BankTransactions: []NormalizedBankTransaction{post2},
	})
	if err != nil || !resBPost.Ready || !resBPost.Applied || resBPost.PromotedCount != 1 {
		t.Fatalf("Household B promote failed: res=%+v err=%v", resBPost, err)
	}

	// Compare final settled cash and pendingCount between both orders -> must be 100% identical ($957.90, pendingCount=0).
	bmA, err := hA.MonthlyBudget(ctx, "2026-06")
	if err != nil {
		t.Fatalf("MonthlyBudget A: %v", err)
	}
	bmB, err := hB.MonthlyBudget(ctx, "2026-06")
	if err != nil {
		t.Fatalf("MonthlyBudget B: %v", err)
	}
	closeA, _ := bmA.Closing.Value()
	closeB, _ := bmB.Closing.Value()
	if closeA.Cents() != 95790 || closeB.Cents() != 95790 {
		t.Fatalf("expected identical closing $957.90 across both orders, got A=%s B=%s", closeA, closeB)
	}
	pCountA, pNetA := readPendingSummaryForTest(t, ctx, storeA, "bank:checking-1", DataSourceDomainTransactions)
	pCountB, pNetB := readPendingSummaryForTest(t, ctx, storeB, "bank:checking-1", DataSourceDomainTransactions)
	if pCountA != 0 || pNetA.Cents() != 0 || pCountB != 0 || pNetB.Cents() != 0 {
		t.Fatalf("expected 0 pending across both orders, got A=(%d,%s) B=(%d,%s)", pCountA, pNetA, pCountB, pNetB)
	}

	// Same-ID promotion (pending -> posted on identical externalRecordId with tip change) + invalid transition guards.
	resSamePend, err := hA.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-1",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "same-id-1",
			TargetRef:        "bank:checking-1",
			Status:           SourceRecordStatePending,
			EffectiveDate:    "2026-06-15",
			AuthorizedDate:   "2026-06-15",
			Amount:           USDFromCents(-3000),
			Payee:            "CAFE SOL",
			ObservedAt:       "2026-06-15T10:00:00Z",
		}},
	})
	if err != nil || !resSamePend.Applied || resSamePend.PendingCount != 1 {
		t.Fatalf("same-ID pending failed: res=%+v err=%v", resSamePend, err)
	}
	resSamePost, err := hA.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-1",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "same-id-1",
			TargetRef:        "bank:checking-1",
			Status:           SourceRecordStatePosted,
			EffectiveDate:    "2026-06-16",
			Amount:           USDFromCents(-3600),
			Payee:            "CAFE SOL",
			ObservedAt:       "2026-06-16T10:00:00Z",
		}},
	})
	if err != nil || !resSamePost.Applied || resSamePost.PromotedCount != 1 || resSamePost.Items[0].Status != IngestItemStatusPromoted {
		t.Fatalf("same-ID promotion failed: res=%+v err=%v", resSamePost, err)
	}
	// Late pending for same-id-1 returns ignored_stale_pending.
	resSameLate, err := hA.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-1",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "same-id-1",
			TargetRef:        "bank:checking-1",
			Status:           SourceRecordStatePending,
			EffectiveDate:    "2026-06-15",
			Amount:           USDFromCents(-3000),
			Payee:            "CAFE SOL",
			ObservedAt:       "2026-06-17T10:00:00Z",
		}},
	})
	if err != nil || !resSameLate.Applied || resSameLate.IgnoredStaleCount != 1 {
		t.Fatalf("same-ID late pending failed: res=%+v err=%v", resSameLate, err)
	}
	// Expiring an already-posted record fails closed with invalid_pending_transition.
	resBadExp, err := hA.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-1",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "same-id-1",
			TargetRef:        "bank:checking-1",
			Status:           SourceRecordStateExpired,
			EffectiveDate:    "2026-06-17",
			Amount:           USDFromCents(-3600),
			Payee:            "CAFE SOL",
			ObservedAt:       "2026-06-17T12:00:00Z",
		}},
	})
	if err != nil || resBadExp.Ready || resBadExp.Applied || resBadExp.ConflictCount != 1 ||
		resBadExp.Conflicts[0].Code != IngestConflictInvalidPendingTransition {
		t.Fatalf("expected invalid_pending_transition when expiring posted record: res=%+v err=%v", resBadExp, err)
	}

	verifyStoreIntegrityForTest(t, ctx, storeA)
	verifyStoreIntegrityForTest(t, ctx, storeB)
}

func TestIngestNormalizedBatchCoexistenceWithImportBankStatement(t *testing.T) {
	ctx := t.Context()
	h, store := openIngestTestHousehold(t, true)

	// 1. Legacy OFX deposit import onto destination "checking-1".
	ofx1 := depositOFXStatement("BANK-OFX-1", "OFX-ACCT-1", "OFX-FIT-1", "20260602", "-100.00", "GROCERY OFX")
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "BANK-OFX-1",
		AccountID:   "OFX-ACCT-1",
		Destination: "checking-1",
		Statement:   ofx1,
	}); err != nil {
		t.Fatalf("initial OFX import failed: %v", err)
	}

	// Verify legacy OFX BankPosting JSON has ZERO wire impact (no provenance keys emitted).
	if err := store.View(ctx, func(tx household.Reader) error {
		rows, err := storage.Scan(tx, "budget")
		if err != nil {
			return err
		}
		foundLegacy := false
		for _, row := range rows {
			if !strings.HasPrefix(row.Parts[0], "@bank/") {
				continue
			}
			foundLegacy = true
			if strings.Contains(string(row.Value), "SourceID") || strings.Contains(string(row.Value), "ExternalRecordID") {
				t.Fatalf("legacy OFX posting leaked normalized provenance fields: %s", string(row.Value))
			}
		}
		if !foundLegacy {
			t.Fatal("expected persisted legacy @bank/ posting")
		}
		return nil
	}); err != nil {
		t.Fatalf("inspect legacy posting wire format: %v", err)
	}

	// 2. Bind a normalized aggregator source to the SAME canonical bank:checking-1 and ingest a posted tx.
	saveIngestTestSource(t, h, "agg-chk", DataSourceKindAggregator, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainTransactions},
		[]AccountSourceBinding{{
			TargetRef:         "bank:checking-1",
			ExternalAccountID: "AGG-EXT-99",
			BankAccountKind:   BankAccountKindDeposit,
			BankID:            "AGG-BANK",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 20},
		}},
	)
	resNorm, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-chk",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "norm-tx-1",
			TargetRef:        "bank:checking-1",
			Status:           SourceRecordStatePosted,
			EffectiveDate:    "2026-06-05",
			Amount:           USDFromCents(-4525),
			Payee:            "COFFEE NORM",
			ObservedAt:       "2026-06-05T09:00:00Z",
		}},
	})
	if err != nil || !resNorm.Ready || !resNorm.Applied || resNorm.AppliedCount != 1 {
		t.Fatalf("normalized ingest alongside OFX failed: res=%+v err=%v", resNorm, err)
	}

	// 3. Subsequent OFX deposit import on the SAME checking-1 coexists cleanly with normalized postings!
	ofx2 := depositOFXStatement("BANK-OFX-1", "OFX-ACCT-1", "OFX-FIT-2", "20260608", "-25.50", "PHARMACY OFX")
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "BANK-OFX-1",
		AccountID:   "OFX-ACCT-1",
		Destination: "checking-1",
		Statement:   ofx2,
	}); err != nil {
		t.Fatalf("subsequent OFX deposit import failed to coexist with normalized posting: %v", err)
	}

	plan := readBudgetPlanForTest(t, ctx, store)
	if len(plan.BankPostings) != 3 {
		t.Fatalf("expected 3 coexisting BankPostings (2 OFX + 1 normalized), got %d", len(plan.BankPostings))
	}

	// 4. Legacy non-normalized cross-account rejection MUST remain intact (different OFX bank/account -> same checking-1).
	ofxOtherBank := depositOFXStatement("OTHER-BANK", "OTHER-ACCT", "OFX-FIT-3", "20260609", "-10.00", "OTHER")
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "OTHER-BANK",
		AccountID:   "OTHER-ACCT",
		Destination: "checking-1",
		Statement:   ofxOtherBank,
	}); err == nil || !strings.Contains(err.Error(), "bank account and destination conflict") {
		t.Fatalf("expected legacy cross-account rejection, got %v", err)
	}

	// 5. CreditCard enforcement MUST remain intact even when destination ONLY has normalized deposit postings.
	saveIngestTestSource(t, h, "agg-norm-only", DataSourceKindAggregator, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainTransactions},
		[]AccountSourceBinding{{
			TargetRef:         "bank:deposit-only",
			ExternalAccountID: "AGG-DEP-2",
			BankAccountKind:   BankAccountKindDeposit,
			BankID:            "AGG-BANK-2",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
		}},
	)
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-norm-only",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "dep-tx-1",
			TargetRef:        "bank:deposit-only",
			Status:           SourceRecordStatePosted,
			EffectiveDate:    "2026-06-05",
			Amount:           USDFromCents(-1500),
			Payee:            "BAKERY",
			ObservedAt:       "2026-06-05T10:00:00Z",
		}},
	}); err != nil {
		t.Fatalf("normalized deposit-only ingest failed: %v", err)
	}
	ccOFX := creditCardOFXStatement("CC-ACCT-9", "CC-FIT-1", "20260606", "-50.00", "CARD CHARGE")
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "ISSUER",
		AccountID:   "CC-ACCT-9",
		Destination: "deposit-only",
		Statement:   ccOFX,
	}); err == nil || !strings.Contains(err.Error(), "account type conflicts with a saved mapping") {
		t.Fatalf("expected CreditCard conflict on normalized deposit destination, got %v", err)
	}

	// 6. Cross-destination collision with normalized posting's (Bank, Account) still rejected.
	ofxCollide := depositOFXStatement("AGG-BANK-2", "AGG-DEP-2", "OFX-COL-1", "20260607", "-12.00", "COLLIDE")
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "AGG-BANK-2",
		AccountID:   "AGG-DEP-2",
		Destination: "different-dest",
		Statement:   ofxCollide,
	}); err == nil || !strings.Contains(err.Error(), "bank account and destination conflict") {
		t.Fatalf("expected cross-destination collision rejection, got %v", err)
	}

	// 7. Credit-card normalized postings coexist with credit-card OFX and reject deposit OFX.
	saveIngestTestSource(t, h, "agg-card-reg", DataSourceKindAggregator, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainTransactions},
		[]AccountSourceBinding{{
			TargetRef:         "bank:card-reg-1",
			ExternalAccountID: "AGG-CC-1",
			BankAccountKind:   BankAccountKindCreditCard,
			BankID:            "AGG-CARD-BANK",
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
		}},
	)
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-card-reg",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "cc-norm-1",
			TargetRef:        "bank:card-reg-1",
			Status:           SourceRecordStatePosted,
			EffectiveDate:    "2026-06-05",
			Amount:           USDFromCents(-3500),
			Payee:            "CARD MERCHANT",
			ObservedAt:       "2026-06-05T12:00:00Z",
		}},
	}); err != nil {
		t.Fatalf("normalized credit-card ingest failed: %v", err)
	}
	depWrongOFX := depositOFXStatement("DEP-BANK", "DEP-ACCT", "DEP-WRONG-1", "20260607", "-15.00", "WRONG KIND")
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "DEP-BANK",
		AccountID:   "DEP-ACCT",
		Destination: "card-reg-1",
		Statement:   depWrongOFX,
	}); err == nil || !strings.Contains(err.Error(), "account type conflicts with a saved mapping") {
		t.Fatalf("expected CreditCard mismatch rejecting deposit OFX on normalized card-reg-1, got %v", err)
	}
	ccCoexistOFX := creditCardOFXStatement("OFX-CC-77", "CC-FIT-COEXIST", "20260606", "-22.00", "CARD OFX")
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "ISSUER-CC",
		AccountID:   "OFX-CC-77",
		Destination: "card-reg-1",
		Statement:   ccCoexistOFX,
	}); err != nil {
		t.Fatalf("credit-card OFX should coexist with normalized credit-card posting: %v", err)
	}
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "DEP-BANK",
		AccountID:   "DEP-ACCT",
		Destination: "card-reg-1",
		Statement:   depWrongOFX,
	}); err == nil || (!strings.Contains(err.Error(), "account type conflicts") && !strings.Contains(err.Error(), "bank account and destination conflict")) {
		t.Fatalf("expected rejection of mismatched deposit OFX after credit-card OFX coexistence, got %v", err)
	}

	verifyStoreIntegrityForTest(t, ctx, store)
}

func TestIngestNormalizedBatchBankBalancesAuthorityAndCardStatementsZero(t *testing.T) {
	ctx := t.Context()
	h, store := openIngestTestHousehold(t, true)

	// Save canonical card schedule for card statements.
	if _, err := h.SaveCard(ctx, SaveCardRequest{
		ID:         "sapphire",
		Name:       "Sapphire Reserve",
		ClosingDay: 15,
		PaymentDay: 10,
	}); err != nil {
		t.Fatalf("SaveCard: %v", err)
	}

	// Register two sources on the same canonical bank:checking-1 and card:sapphire:
	// primary-stmt (rank 10, higher authority) and secondary-agg (rank 20, lower authority).
	saveIngestTestSource(t, h, "primary-stmt", DataSourceKindStatementFile, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainBalances, DataSourceDomainStatements},
		[]AccountSourceBinding{
			{
				TargetRef:         "bank:checking-1",
				ExternalAccountID: "stmt-chk-1",
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 10},
			},
			{
				TargetRef:         "card:sapphire",
				ExternalAccountID: "stmt-card-1",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainStatements},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainStatements: 10},
			},
		},
	)
	saveIngestTestSource(t, h, "secondary-agg", DataSourceKindAggregator, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainBalances, DataSourceDomainStatements},
		[]AccountSourceBinding{
			{
				TargetRef:         "bank:checking-1",
				ExternalAccountID: "agg-chk-1",
				BankAccountKind:   BankAccountKindDeposit,
				SupportedDomains:  []DataSourceDomain{DataSourceDomainBalances},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainBalances: 20},
			},
			{
				TargetRef:         "card:sapphire",
				ExternalAccountID: "agg-card-1",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainStatements},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainStatements: 20},
			},
		},
	)

	// --- bankBalances: higher-authority posts $2,000.00 on 2026-06-30 ---
	resPriBal, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "primary-stmt",
		BankBalances: []NormalizedBankBalance{{
			ExternalRecordID: "bal-pri-jun",
			TargetRef:        "bank:checking-1",
			EffectiveDate:    "2026-06-30",
			Balance:          USDFromCents(200000),
			ObservedAt:       "2026-06-30T23:00:00Z",
		}},
	})
	if err != nil || !resPriBal.Ready || !resPriBal.Applied || resPriBal.AppliedCount != 1 {
		t.Fatalf("primary bankBalance failed: res=%+v err=%v", resPriBal, err)
	}

	// Lower-authority disagrees ($1,995.00 vs $2,000.00) -> fails closed with authority_conflict.
	resSecConflict, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-agg",
		BankBalances: []NormalizedBankBalance{{
			ExternalRecordID: "bal-sec-jun-bad",
			TargetRef:        "bank:checking-1",
			EffectiveDate:    "2026-06-30",
			Balance:          USDFromCents(199500),
			ObservedAt:       "2026-06-30T23:30:00Z",
		}},
	})
	if err != nil || resSecConflict.Ready || resSecConflict.Applied || resSecConflict.ConflictCount != 1 {
		t.Fatalf("expected authority_conflict on lower-authority bankBalance: res=%+v err=%v", resSecConflict, err)
	}
	if c := resSecConflict.Conflicts[0]; c.Code != IngestConflictAuthorityConflict ||
		c.ExistingSourceID != "primary-stmt" || c.ExistingAuthorityRank != 10 || c.ExistingValue != "2000.00" ||
		c.IncomingSourceID != "secondary-agg" || c.IncomingAuthorityRank != 20 || c.IncomingValue != "1995.00" {
		t.Fatalf("unexpected bankBalance conflict metadata: %+v", c)
	}

	// Lower-authority agrees ($2,000.00) -> corroborated; replay -> duplicate.
	resSecCorr, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-agg",
		BankBalances: []NormalizedBankBalance{{
			ExternalRecordID: "bal-sec-jun-ok",
			TargetRef:        "bank:checking-1",
			EffectiveDate:    "2026-06-30",
			Balance:          USDFromCents(200000),
			ObservedAt:       "2026-06-30T23:35:00Z",
		}},
	})
	if err != nil || !resSecCorr.Ready || !resSecCorr.Applied || resSecCorr.CorroboratedCount != 1 {
		t.Fatalf("expected corroborated bankBalance: res=%+v err=%v", resSecCorr, err)
	}
	resSecDup, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-agg",
		BankBalances: []NormalizedBankBalance{{
			ExternalRecordID: "bal-sec-jun-ok",
			TargetRef:        "bank:checking-1",
			EffectiveDate:    "2026-06-30",
			Balance:          USDFromCents(200000),
			ObservedAt:       "2026-07-01T00:05:00Z",
		}},
	})
	if err != nil || !resSecDup.Ready || !resSecDup.Applied || resSecDup.DuplicateCount != 1 {
		t.Fatalf("expected duplicate bankBalance replay: res=%+v err=%v", resSecDup, err)
	}

	// Reverse order on 2026-07-31: lower-authority posts $2,100.00 first, then higher-authority posts $2,150.00.
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-agg",
		BankBalances: []NormalizedBankBalance{{
			ExternalRecordID: "bal-sec-jul",
			TargetRef:        "bank:checking-1",
			EffectiveDate:    "2026-07-31",
			Balance:          USDFromCents(210000),
			ObservedAt:       "2026-07-31T18:00:00Z",
		}},
	}); err != nil {
		t.Fatalf("secondary jul balance failed: %v", err)
	}
	// Default fail_closed requires explicit authoritative_supersedes.
	resNeedOverride, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "primary-stmt",
		BankBalances: []NormalizedBankBalance{{
			ExternalRecordID: "bal-pri-jul",
			TargetRef:        "bank:checking-1",
			EffectiveDate:    "2026-07-31",
			Balance:          USDFromCents(215000),
			ObservedAt:       "2026-07-31T23:00:00Z",
		}},
	})
	if err != nil || resNeedOverride.Ready || resNeedOverride.Applied || resNeedOverride.ConflictCount != 1 ||
		resNeedOverride.Conflicts[0].Code != IngestConflictAuthorityOverrideReq {
		t.Fatalf("expected authority_override_required: res=%+v err=%v", resNeedOverride, err)
	}
	// With conflictPolicy=authoritative_supersedes, higher-authority supersedes lower-authority cleanly.
	resSupersede, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:       "primary-stmt",
		ConflictPolicy: IngestConflictPolicyAuthoritativeSupersedes,
		BankBalances: []NormalizedBankBalance{{
			ExternalRecordID: "bal-pri-jul",
			TargetRef:        "bank:checking-1",
			EffectiveDate:    "2026-07-31",
			Balance:          USDFromCents(215000),
			ObservedAt:       "2026-07-31T23:00:00Z",
		}},
	})
	if err != nil || !resSupersede.Ready || !resSupersede.Applied || resSupersede.AppliedCount != 1 {
		t.Fatalf("expected authoritative_supersedes to apply: res=%+v err=%v", resSupersede, err)
	}
	planAfterSup := readBudgetPlanForTest(t, ctx, store)
	var julBalances []int64
	for _, b := range planAfterSup.BankLedgerBalances {
		if b.Destination == "checking-1" && b.Date == "2026-07-31" {
			julBalances = append(julBalances, b.Cents)
		}
	}
	if len(julBalances) != 1 || julBalances[0] != 215000 {
		t.Fatalf("expected single superseded ledger balance 215000 on 2026-07-31, got %v", julBalances)
	}
	// Replaying the superseded lower-authority observation fails closed with authority_conflict (not mutated_posted_record).
	resReplaySup, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-agg",
		BankBalances: []NormalizedBankBalance{{
			ExternalRecordID: "bal-sec-jul",
			TargetRef:        "bank:checking-1",
			EffectiveDate:    "2026-07-31",
			Balance:          USDFromCents(210000),
			ObservedAt:       "2026-08-01T00:00:00Z",
		}},
	})
	if err != nil || resReplaySup.Ready || resReplaySup.Applied || resReplaySup.ConflictCount != 1 ||
		resReplaySup.Conflicts[0].Code != IngestConflictAuthorityConflict {
		t.Fatalf("expected authority_conflict when replaying superseded lower-authority balance: res=%+v err=%v", resReplaySup, err)
	}

	// --- cardStatements: explicit $0.00 preservation + corroboration + conflict + superseding ---
	resZeroCard, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "primary-stmt",
		CardStatements: []NormalizedCardStatement{{
			ExternalRecordID:   "stmt-pri-2026-07",
			TargetRef:          "card:sapphire",
			StatementCloseDate: "2026-06-15",
			PaymentDate:        "2026-07-10",
			StatementBalance:   USDFromCents(0), // explicit $0.00!
			ObservedAt:         "2026-06-16T08:00:00Z",
		}},
	})
	if err != nil || !resZeroCard.Ready || !resZeroCard.Applied || resZeroCard.AppliedCount != 1 {
		t.Fatalf("explicit $0.00 card statement failed: res=%+v err=%v", resZeroCard, err)
	}
	// UpcomingCardStatements MUST report StatementEntered == true for explicit $0.00!
	upcoming, err := h.UpcomingCardStatements(ctx, "2026-07")
	if err != nil {
		t.Fatalf("UpcomingCardStatements: %v", err)
	}
	if len(upcoming) != 1 || upcoming[0].CardID != "sapphire" || !upcoming[0].StatementEntered {
		t.Fatalf("expected StatementEntered=true for explicit $0.00 card statement, got %+v", upcoming)
	}
	// SourceRecord MUST persist non-nil Amount == $0.00.
	if err := store.View(ctx, func(tx household.Reader) error {
		_, env, ok, err := loadSourceRecordByPartsTx(tx, "primary-stmt", DataSourceDomainStatements, "stmt-pri-2026-07")
		if err != nil || !ok {
			t.Fatalf("load card SourceRecord: ok=%v err=%v", ok, err)
		}
		if env.Payload.Amount == nil || env.Payload.Amount.Cents() != 0 {
			t.Fatalf("expected explicit non-nil $0.00 Amount on SourceRecord, got %+v", env.Payload.Amount)
		}
		return nil
	}); err != nil {
		t.Fatalf("view card SourceRecord: %v", err)
	}

	// Lower-authority corroborating $0.00 succeeds; disagreeing with $15.00 fails closed.
	resCardCorr, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-agg",
		CardStatements: []NormalizedCardStatement{{
			ExternalRecordID:   "stmt-sec-2026-07-ok",
			TargetRef:          "card:sapphire",
			StatementCloseDate: "2026-06-15",
			PaymentDate:        "2026-07-10",
			StatementBalance:   USDFromCents(0),
			ObservedAt:         "2026-06-16T09:00:00Z",
		}},
	})
	if err != nil || !resCardCorr.Ready || !resCardCorr.Applied || resCardCorr.CorroboratedCount != 1 {
		t.Fatalf("expected corroborated $0.00 card statement: res=%+v err=%v", resCardCorr, err)
	}
	resCardConf, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-agg",
		CardStatements: []NormalizedCardStatement{{
			ExternalRecordID:   "stmt-sec-2026-07-bad",
			TargetRef:          "card:sapphire",
			StatementCloseDate: "2026-06-15",
			PaymentDate:        "2026-07-10",
			StatementBalance:   USDFromCents(1500),
			ObservedAt:         "2026-06-16T09:30:00Z",
		}},
	})
	if err != nil || resCardConf.Ready || resCardConf.Applied || resCardConf.ConflictCount != 1 ||
		resCardConf.Conflicts[0].Code != IngestConflictAuthorityConflict ||
		resCardConf.Conflicts[0].ExistingValue != "0.00" || resCardConf.Conflicts[0].IncomingValue != "15.00" {
		t.Fatalf("expected authority_conflict on disagreeing card statement: res=%+v err=%v", resCardConf, err)
	}

	// Lower-authority posts 2026-08 statement with 1-day weekend close shift (2026-07-14),
	// higher-authority disagrees (2026-07-15) -> authority_override_required then authoritative_supersedes.
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "secondary-agg",
		CardStatements: []NormalizedCardStatement{{
			ExternalRecordID:   "stmt-sec-2026-08",
			TargetRef:          "card:sapphire",
			StatementCloseDate: "2026-07-14",
			PaymentDate:        "2026-08-10",
			StatementBalance:   USDFromCents(45000),
			ObservedAt:         "2026-07-15T08:00:00Z",
		}},
	}); err != nil {
		t.Fatalf("secondary 2026-08 card statement failed: %v", err)
	}
	resCardNeedOverride, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "primary-stmt",
		CardStatements: []NormalizedCardStatement{{
			ExternalRecordID:   "stmt-pri-2026-08",
			TargetRef:          "card:sapphire",
			StatementCloseDate: "2026-07-15",
			PaymentDate:        "2026-08-10",
			StatementBalance:   USDFromCents(47550),
			ObservedAt:         "2026-07-16T08:00:00Z",
		}},
	})
	if err != nil || resCardNeedOverride.Ready || resCardNeedOverride.Applied || resCardNeedOverride.ConflictCount != 1 ||
		resCardNeedOverride.Conflicts[0].Code != IngestConflictAuthorityOverrideReq ||
		resCardNeedOverride.Conflicts[0].ExistingSourceID != "secondary-agg" {
		t.Fatalf("expected authority_override_required across same paymentMonth: res=%+v err=%v", resCardNeedOverride, err)
	}
	resCardSup, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:       "primary-stmt",
		ConflictPolicy: IngestConflictPolicyAuthoritativeSupersedes,
		CardStatements: []NormalizedCardStatement{{
			ExternalRecordID:   "stmt-pri-2026-08",
			TargetRef:          "card:sapphire",
			StatementCloseDate: "2026-07-15",
			PaymentDate:        "2026-08-10",
			StatementBalance:   USDFromCents(47550),
			ObservedAt:         "2026-07-16T08:00:00Z",
		}},
	})
	if err != nil || !resCardSup.Ready || !resCardSup.Applied || resCardSup.AppliedCount != 1 {
		t.Fatalf("expected authoritative_supersedes on card statement: res=%+v err=%v", resCardSup, err)
	}
	upcomingAug, err := h.UpcomingCardStatements(ctx, "2026-08")
	if err != nil {
		t.Fatalf("UpcomingCardStatements(2026-08): %v", err)
	}
	if len(upcomingAug) != 1 || !upcomingAug[0].StatementEntered {
		t.Fatalf("expected StatementEntered=true for superseded card statement, got %+v", upcomingAug)
	}
	planAfterCardSup := readBudgetPlanForTest(t, ctx, store)
	foundCardAug := false
	for _, e := range planAfterCardSup.Entries {
		if e.ID == "@statement/sapphire/2026-08" {
			foundCardAug = true
			if e.Amount != 47550 {
				t.Fatalf("expected superseded card statement amount 47550, got %d", e.Amount)
			}
		}
	}
	if !foundCardAug {
		t.Fatal("expected persisted @statement/sapphire/2026-08 entry")
	}
	// Verify superseded SourceRecord preserves its original ObservedAt provenance.
	if err := store.View(ctx, func(tx household.Reader) error {
		_, supEnv, ok, err := loadSourceRecordByPartsTx(tx, "secondary-agg", DataSourceDomainStatements, "stmt-sec-2026-08")
		if err != nil || !ok {
			t.Fatalf("load superseded card SourceRecord: ok=%v err=%v", ok, err)
		}
		if supEnv.Payload.LifecycleState != SourceRecordStateSuperseded || supEnv.Payload.ObservedAt != "2026-07-15T08:00:00Z" {
			t.Fatalf("unexpected superseded card SourceRecord provenance: %+v", supEnv.Payload)
		}
		return nil
	}); err != nil {
		t.Fatalf("verify superseded card provenance: %v", err)
	}
	// dryRun rejects out-of-range card statement balance identically to SaveCardStatement.
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "primary-stmt",
		DryRun:   true,
		CardStatements: []NormalizedCardStatement{{
			ExternalRecordID:   "stmt-too-big",
			TargetRef:          "card:sapphire",
			StatementCloseDate: "2026-08-15",
			PaymentDate:        "2026-09-10",
			StatementBalance:   USDFromCents(100_000_000_01),
			ObservedAt:         "2026-08-16T08:00:00Z",
		}},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected dryRun ErrInvalidInput for out-of-range card statement balance, got %v", err)
	}

	verifyStoreIntegrityForTest(t, ctx, store)
}

func TestIngestNormalizedBatchDryRunAtomicityCapsAndSecrets(t *testing.T) {
	ctx := t.Context()
	h, store := openIngestTestHousehold(t, true)

	saveIngestTestSource(t, h, "agg-safe", DataSourceKindAggregator, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
		[]AccountSourceBinding{{
			TargetRef:         "bank:checking-1",
			ExternalAccountID: "safe-chk-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
			DomainAuthority: map[DataSourceDomain]int{
				DataSourceDomainTransactions: 10,
				DataSourceDomainBalances:     10,
			},
		}},
	)

	// 1. dryRun: true runs strictly inside read-only View (works even on WithReadOnlyStore!) and writes ZERO bytes.
	roHousehold, err := WithReadOnlyStore(store)
	if err != nil {
		t.Fatalf("WithReadOnlyStore: %v", err)
	}
	dryRes, err := roHousehold.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-safe",
		DryRun:   true,
		BankTransactions: []NormalizedBankTransaction{
			{
				ExternalRecordID: "dry-pend-1",
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStatePending,
				EffectiveDate:    "2026-06-10",
				Amount:           USDFromCents(-2500),
				Payee:            "DRY RUN PENDING",
				ObservedAt:       "2026-06-10T10:00:00Z",
			},
			{
				ExternalRecordID:          "dry-post-1",
				TargetRef:                 "bank:checking-1",
				Status:                    SourceRecordStatePosted,
				ReplacesPendingExternalID: "dry-pend-1",
				EffectiveDate:             "2026-06-11",
				Amount:                    USDFromCents(-3000),
				Payee:                     "DRY RUN POSTED",
				ObservedAt:                "2026-06-11T10:00:00Z",
			},
		},
		BankBalances: []NormalizedBankBalance{{
			ExternalRecordID: "dry-bal-1",
			TargetRef:        "bank:checking-1",
			EffectiveDate:    "2026-06-11",
			Balance:          USDFromCents(197000),
			ObservedAt:       "2026-06-11T10:05:00Z",
		}},
	})
	if err != nil {
		t.Fatalf("dryRun on ReadOnlyStore failed: %v", err)
	}
	if !dryRes.DryRun || !dryRes.Ready || dryRes.Applied || dryRes.AppliedCount != 0 || dryRes.TotalItems != 3 {
		t.Fatalf("unexpected dryRun result: %+v", dryRes)
	}
	if dryRes.Items[0].Status != IngestItemStatusPendingRecorded ||
		dryRes.Items[1].Status != IngestItemStatusPromoted ||
		dryRes.Items[2].Status != IngestItemStatusApplied {
		t.Fatalf("unexpected dryRun item evaluations: %+v", dryRes.Items)
	}
	// Prove ZERO writes occurred in storage.
	if plan := readBudgetPlanForTest(t, ctx, store); len(plan.BankPostings) != 0 || len(plan.BankLedgerBalances) != 0 {
		t.Fatalf("dryRun mutated budget tables: postings=%d balances=%d", len(plan.BankPostings), len(plan.BankLedgerBalances))
	}
	if err := store.View(ctx, func(tx household.Reader) error {
		recs, err := listActiveSourceRecordsTx(tx)
		if err != nil {
			return err
		}
		if len(recs) != 0 {
			t.Fatalf("dryRun wrote %d SourceRecords", len(recs))
		}
		return nil
	}); err != nil {
		t.Fatalf("verify dryRun zero source records: %v", err)
	}

	// 2. Atomic rollback on duplicate externalRecordId within a single batch.
	dupBatchRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-safe",
		BankTransactions: []NormalizedBankTransaction{
			{
				ExternalRecordID: "tx-good-1",
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStatePosted,
				EffectiveDate:    "2026-06-10",
				Amount:           USDFromCents(-1000),
				Payee:            "GOOD ROW",
				ObservedAt:       "2026-06-10T10:00:00Z",
			},
			{
				ExternalRecordID: "tx-good-1",
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStatePosted,
				EffectiveDate:    "2026-06-10",
				Amount:           USDFromCents(-1000),
				Payee:            "DUP ROW",
				ObservedAt:       "2026-06-10T10:01:00Z",
			},
		},
	})
	if err != nil || dupBatchRes.Ready || dupBatchRes.Applied || dupBatchRes.ConflictCount != 1 ||
		dupBatchRes.Conflicts[0].Code != IngestConflictDuplicateExternalIDBatch {
		t.Fatalf("expected duplicate_external_id_in_batch rollback: res=%+v err=%v", dupBatchRes, err)
	}
	if plan := readBudgetPlanForTest(t, ctx, store); len(plan.BankPostings) != 0 {
		t.Fatalf("duplicate batch failed to roll back tx-good-1: postings=%d", len(plan.BankPostings))
	}

	// 3. Atomic rollback on validation error on second item (unbound destination).
	_, err = h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-safe",
		BankTransactions: []NormalizedBankTransaction{
			{
				ExternalRecordID: "tx-valid-first",
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStatePosted,
				EffectiveDate:    "2026-06-10",
				Amount:           USDFromCents(-1000),
				Payee:            "VALID FIRST",
				ObservedAt:       "2026-06-10T10:00:00Z",
			},
			{
				ExternalRecordID: "tx-unbound-second",
				TargetRef:        "bank:unbound-acct",
				Status:           SourceRecordStatePosted,
				EffectiveDate:    "2026-06-10",
				Amount:           USDFromCents(-500),
				Payee:            "UNBOUND SECOND",
				ObservedAt:       "2026-06-10T10:01:00Z",
			},
		},
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unbound targetRef, got %v", err)
	}
	if plan := readBudgetPlanForTest(t, ctx, store); len(plan.BankPostings) != 0 {
		t.Fatalf("validation error failed to roll back tx-valid-first: postings=%d", len(plan.BankPostings))
	}

	// 4. 2,000-item batch cap enforcement.
	overCap := make([]NormalizedBankTransaction, IngestNormalizedBatchMaxItems+1)
	for i := range overCap {
		overCap[i] = NormalizedBankTransaction{
			ExternalRecordID: fmt.Sprintf("cap-%d", i),
			TargetRef:        "bank:checking-1",
			Status:           SourceRecordStatePending,
			EffectiveDate:    "2026-06-10",
			Amount:           USDFromCents(-100),
			Payee:            "CAP ITEM",
			ObservedAt:       "2026-06-10T10:00:00Z",
		}
	}
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:         "agg-safe",
		BankTransactions: overCap,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for 2001-item batch, got %v", err)
	}

	// 5. Credential/secret rejection with sanitized error (never echoing secret tokens).
	secretPayloads := []struct {
		name  string
		token string
	}{
		{name: "simplefin_url", token: "https://user:supersecretpass@bridge.simplefin.org/api"},
		{name: "jwt_bearer", token: "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"},
		{name: "plaid_access", token: "access-production-12345678-1234-1234-1234-1234567890ab"},
		{name: "bip39_seed", token: "abandon ability able about above absent absorb abstract absurd abuse access accident"},
	}
	for _, sc := range secretPayloads {
		_, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
			SourceID: "agg-safe",
			BankTransactions: []NormalizedBankTransaction{{
				ExternalRecordID: "sec-" + sc.name,
				TargetRef:        "bank:checking-1",
				Status:           SourceRecordStatePending,
				EffectiveDate:    "2026-06-10",
				Amount:           USDFromCents(-1000),
				Payee:            "MERCHANT",
				Memo:             sc.token,
				ObservedAt:       "2026-06-10T10:00:00Z",
			}},
		})
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("secret %s: expected ErrInvalidInput, got %v", sc.name, err)
		}
		if strings.Contains(err.Error(), sc.token) {
			t.Fatalf("secret %s: error echoed rejected credential material: %v", sc.name, err)
		}
	}

	// Verify raw 256-bit hex private key in CanonicalRecordRef is still rejected,
	// while PlanFi's deterministic bank-posting:norm/<sha256> ref is accepted.
	hex64 := strings.Repeat("a", 64)
	goodRefRec := SourceRecord{
		ID:                 "agg-safe|transactions|ref-check",
		SourceID:           "agg-safe",
		ExternalRecordID:   "ref-check",
		TargetRef:          "bank:checking-1",
		Domain:             DataSourceDomainTransactions,
		LifecycleState:     SourceRecordStatePosted,
		EffectiveDate:      "2026-06-10",
		ObservedAt:         "2026-06-10T10:00:00Z",
		ImportedAt:         "2026-06-10T10:01:00Z",
		ValuationPolicy:    ValuationPolicyObserved,
		AuthorityRank:      10,
		CanonicalRecordRef: "bank-posting:norm/" + hex64,
		PayloadDigest:      hex64,
	}
	if err := goodRefRec.Validate(); err != nil {
		t.Fatalf("expected deterministic bank-posting:norm/<sha256> canonicalRecordRef to pass: %v", err)
	}
	badRefRec := goodRefRec
	badRefRec.CanonicalRecordRef = "raw-key:" + hex64
	if err := badRefRec.Validate(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected raw 256-bit hex secret in canonicalRecordRef to fail closed, got %v", err)
	}

	// 6. Unknown/archived DataSource returns ErrNotFound.
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "nonexistent-source",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "x-1",
			TargetRef:        "bank:checking-1",
			Status:           SourceRecordStatePending,
			EffectiveDate:    "2026-06-10",
			Amount:           USDFromCents(-1000),
			Payee:            "MERCHANT",
			ObservedAt:       "2026-06-10T10:00:00Z",
		}},
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for nonexistent DataSource, got %v", err)
	}
	archSrc := saveIngestTestSource(t, h, "agg-archived", DataSourceKindAggregator, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainTransactions},
		[]AccountSourceBinding{{
			TargetRef:         "bank:checking-1",
			ExternalAccountID: "arch-chk-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
			DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 30},
		}},
	)
	if _, err := h.ArchiveDataSource(ctx, ArchiveDataSourceRequest{
		ID:               "agg-archived",
		ExpectedRevision: archSrc.Revision,
		EffectiveAt:      "2026-06-02",
	}); err != nil {
		t.Fatalf("ArchiveDataSource: %v", err)
	}
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-archived",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "x-arch-1",
			TargetRef:        "bank:checking-1",
			Status:           SourceRecordStatePending,
			EffectiveDate:    "2026-06-10",
			Amount:           USDFromCents(-1000),
			Payee:            "MERCHANT",
			ObservedAt:       "2026-06-10T10:00:00Z",
		}},
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for archived DataSource, got %v", err)
	}

	// 7. Coverage-only batch commits atomically via recordSyncCoverageTx.
	covOnlyRes, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "agg-safe",
		CoverageUpdate: &RecordSyncCoverageRequest{
			SourceID:       "agg-safe",
			Domain:         DataSourceDomainTransactions,
			TargetRef:      "bank:checking-1",
			Status:         SyncCoverageStatusNoActivity,
			CoveredFrom:    "2026-06-01",
			CoveredThrough: "2026-06-10",
			LastSyncedAt:   "2026-06-10T10:00:00Z",
			NewRecordCount: 0,
		},
	})
	if err != nil {
		t.Fatalf("coverage-only IngestNormalizedBatch: %v", err)
	}
	if !covOnlyRes.Ready || !covOnlyRes.Applied || covOnlyRes.Coverage == nil {
		t.Fatalf("expected atomic coverageUpdate commit, got %+v", covOnlyRes)
	}
	if covOnlyRes.Coverage.Payload.Status != SyncCoverageStatusNoActivity || covOnlyRes.Coverage.Payload.CoveredThrough != "2026-06-10" {
		t.Fatalf("unexpected committed coverage payload: %+v", covOnlyRes.Coverage.Payload)
	}

	verifyStoreIntegrityForTest(t, ctx, store)
}

func TestSourceRecordPersistenceDigestAndRace(t *testing.T) {
	ctx := t.Context()
	h, store := openIngestTestHousehold(t, false)

	saveIngestTestSource(t, h, "race-src", DataSourceKindAggregator, ValuationPolicyObserved,
		[]DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
		[]AccountSourceBinding{{
			TargetRef:         "bank:checking-1",
			ExternalAccountID: "race-chk-1",
			BankAccountKind:   BankAccountKindDeposit,
			SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions, DataSourceDomainBalances},
			DomainAuthority: map[DataSourceDomain]int{
				DataSourceDomainTransactions: 10,
				DataSourceDomainBalances:     10,
			},
		}},
	)

	// Payload digest determinism: differs on financial change, identical across observedAt changes.
	tx1 := NormalizedBankTransaction{
		ExternalRecordID: "d-1",
		TargetRef:        "bank:checking-1",
		Status:           SourceRecordStatePosted,
		EffectiveDate:    "2026-06-10",
		Amount:           USDFromCents(-1234),
		Payee:            "MARKET",
		ObservedAt:       "2026-06-10T10:00:00Z",
	}
	tx2 := tx1
	tx2.ObservedAt = "2026-06-12T10:00:00Z"
	d1, err := bankTransactionPayloadDigest(tx1)
	if err != nil {
		t.Fatalf("bankTransactionPayloadDigest(tx1): %v", err)
	}
	d2, err := bankTransactionPayloadDigest(tx2)
	if err != nil {
		t.Fatalf("bankTransactionPayloadDigest(tx2): %v", err)
	}
	if d1 != d2 || len(d1) != 64 {
		t.Fatalf("expected identical 64-char SHA-256 digest across observedAt changes: %q vs %q", d1, d2)
	}
	tx3 := tx1
	tx3.Amount = USDFromCents(-1235)
	d3, err := bankTransactionPayloadDigest(tx3)
	if err != nil || d3 == d1 {
		t.Fatalf("expected digest change on 1-cent amount delta: %q vs %q (err=%v)", d3, d1, err)
	}

	// Direct C0 writeSourceRecordTx revision bump + VerifyReader round-trip.
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	recID, err := FormatSourceRecordID("race-src", DataSourceDomainTransactions, "direct-rec-1")
	if err != nil {
		t.Fatalf("FormatSourceRecordID: %v", err)
	}
	amt := USDFromCents(-5000)
	baseRec := SourceRecord{
		ID:                 recID,
		SourceID:           "race-src",
		ExternalRecordID:   "direct-rec-1",
		TargetRef:          "bank:checking-1",
		Domain:             DataSourceDomainTransactions,
		LifecycleState:     SourceRecordStatePending,
		EffectiveDate:      "2026-06-15",
		ObservedAt:         "2026-06-15T11:55:00Z",
		ImportedAt:         "2026-06-15T12:00:00Z",
		ValuationPolicy:    ValuationPolicyObserved,
		AuthorityRank:      10,
		Amount:             &amt,
		CanonicalRecordRef: "source-record:" + recID,
		PayloadDigest:      d1,
		FieldProvenance: buildFieldProvenance(
			[]string{"/amount", "/effectiveDate"},
			"race-src", "direct-rec-1", "2026-06-15T11:55:00Z", "2026-06-15",
			ValuationPolicyObserved, 10, "",
		),
	}
	if err := store.Update(ctx, func(tx household.Writer) error {
		env1, err := writeSourceRecordTx(tx, now, baseRec, sourceRecordWriteMeta{})
		if err != nil {
			return err
		}
		if env1.Revision != Revision("1") {
			t.Fatalf("expected revision 1, got %s", env1.Revision)
		}
		updated := baseRec
		updated.LifecycleState = SourceRecordStateExpired
		env2, err := writeSourceRecordTx(tx, now.Add(time.Minute), updated, sourceRecordWriteMeta{})
		if err != nil {
			return err
		}
		if env2.Revision != Revision("2") {
			t.Fatalf("expected revision 2, got %s", env2.Revision)
		}
		return nil
	}); err != nil {
		t.Fatalf("writeSourceRecordTx: %v", err)
	}

	// Concurrent dryRun readers + commit writers under -race.
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := IngestNormalizedBatchRequest{
				SourceID: "race-src",
				DryRun:   idx%2 == 0,
				BankTransactions: []NormalizedBankTransaction{{
					ExternalRecordID: fmt.Sprintf("race-tx-%d", idx),
					TargetRef:        "bank:checking-1",
					Status:           SourceRecordStatePosted,
					EffectiveDate:    "2026-06-16",
					Amount:           USDFromCents(-1000 - int64(idx)),
					Payee:            fmt.Sprintf("RACE PAYEE %d", idx),
					ObservedAt:       "2026-06-16T10:00:00Z",
				}},
			}
			res, err := h.IngestNormalizedBatch(ctx, req)
			if err != nil {
				errCh <- err
				return
			}
			if !res.Ready {
				raw, _ := json.Marshal(res)
				errCh <- fmt.Errorf("goroutine %d unexpected not-ready: %s", idx, string(raw))
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent IngestNormalizedBatch error: %v", err)
	}

	// Verify exactly 3 writers committed (idx = 1, 3, 5) and 3 dryRuns wrote zero.
	plan := readBudgetPlanForTest(t, ctx, store)
	if len(plan.BankPostings) != 3 {
		t.Fatalf("expected 3 committed BankPostings from concurrent writers, got %d", len(plan.BankPostings))
	}
	verifyStoreIntegrityForTest(t, ctx, store)
}
