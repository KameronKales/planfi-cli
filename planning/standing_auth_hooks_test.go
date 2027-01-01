package planning

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
)

func assertStandingAuthError(t *testing.T, err error, wantSentinel error, wantDecision StandingAuthorizationDecision, wantReason string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error (%v / %s / %s), got nil", wantSentinel, wantDecision, wantReason)
	}
	if !errors.Is(err, wantSentinel) {
		t.Fatalf("err = %v, want sentinel %v", err, wantSentinel)
	}
	var saErr *StandingAuthorizationError
	if !errors.As(err, &saErr) {
		t.Fatalf("err = %T (%v), want *StandingAuthorizationError", err, err)
	}
	if saErr.Decision != wantDecision {
		t.Fatalf("StandingAuthorizationError.Decision = %q, want %q (reasons=%v)", saErr.Decision, wantDecision, saErr.ReasonCodes)
	}
	if wantReason != "" && !slices.Contains(saErr.ReasonCodes, wantReason) {
		t.Fatalf("StandingAuthorizationError.ReasonCodes = %v, want %q", saErr.ReasonCodes, wantReason)
	}
}

func mustBucketSum(t *testing.T, h *Household, grantID string, cls StandingAuthorizationClass, periodKey string) int64 {
	t.Helper()
	var sum *big.Int
	if err := h.db.View(context.Background(), func(tx household.Reader) error {
		var err error
		sum, err = sumStandingAuthCumulativeUsageTx(tx, grantID, cls, periodKey, "")
		return err
	}); err != nil {
		t.Fatalf("sumStandingAuthCumulativeUsageTx(%s, %s, %s): %v", grantID, cls, periodKey, err)
	}
	return sum.Int64()
}

func TestStandingAuthMaterialityCaseF5EvidenceMinting(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()
	seedStandingAuthEntities(t, h)

	// Seed active data source for bank:checking.
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		EffectiveAt: "2026-05-01",
		Payload: DataSource{
			ID:               "src-chk",
			Name:             "Checking Aggregator",
			Kind:             DataSourceKindAggregator,
			SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
			ValuationPolicy:  ValuationPolicyObserved,
			Bindings: []AccountSourceBinding{{
				TargetRef:         "bank:checking",
				BankAccountKind:   "deposit",
				ExternalAccountID: "ext-chk-1",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource: %v", err)
	}

	// Seed grant with statement_ingestion + merchant_rule_application.
	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: StandingAuthorization{
			ID:               "grant-f5",
			Title:            "F5 Bookkeeper Grant",
			AuthorizedActors: []string{"agent:bookkeeper"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassStatementIngestion:      {Single: saUSDPtr(15000_00), Cumulative: saUSDPtr(50000_00)},
				StandingAuthClassMerchantRuleApplication: {},
			},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization: %v", err)
	}

	// Seed conflicting merchant rules + manually attributed posting for apply-merchant-rules tests.
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "F5-CAFE-CONFLICT",
		Date:        "2026-05-15",
		Name:        "Corner Cafe Downtown",
		Cents:       -1850,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "F5-MANUAL-1",
		Date:        "2026-05-16",
		Name:        "Hardware Supply Co",
		Cents:       -4500,
		Allocations: []budget.PostingAllocation{{Category: "home-repair", Cents: 4500}},
	})
	if _, err := h.SaveMerchantRule(ctx, MerchantRule{
		ID:            "rule-cafe-a",
		Destination:   "checking",
		PayeeContains: "Corner Cafe",
		Category:      "dining",
	}); err != nil {
		t.Fatalf("SaveMerchantRule A: %v", err)
	}
	if _, err := h.SaveMerchantRule(ctx, MerchantRule{
		ID:            "rule-cafe-b",
		Destination:   "checking",
		PayeeContains: "Corner Cafe",
		Category:      "coffee",
	}); err != nil {
		t.Fatalf("SaveMerchantRule B: %v", err)
	}
	if _, err := h.SaveMerchantRule(ctx, MerchantRule{
		ID:            "rule-hardware",
		Destination:   "checking",
		PayeeContains: "Hardware Supply",
		Category:      "shopping",
	}); err != nil {
		t.Fatalf("SaveMerchantRule hardware: %v", err)
	}

	scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope: %v", err)
	}

	// 1. record-sync-coverage is explicitly excluded (always_denied / prohibited_evidence_minting)
	//    and blocked by Layer 2 store wrapper with zero writes.
	evalSync, err := scoped.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
		GrantID:        "grant-f5",
		ActorID:        "agent:bookkeeper",
		OperationClass: string(StandingAuthClassStatementIngestion),
		OperationName:  "record-sync-coverage",
		Impact:         balancePtr(KnownBalance(USDFromCents(0))),
	})
	if err != nil {
		t.Fatalf("EvaluateAuthorization(record-sync-coverage): %v", err)
	}
	if evalSync.Decision != StandingAuthDecisionDenied || !slices.Contains(evalSync.ReasonCodes, StandingAuthReasonProhibitedEvidenceMinting) {
		t.Fatalf("record-sync-coverage eval = %+v, want denied / prohibited_evidence_minting", evalSync)
	}
	beforeSync, _ := h.StateSummary(ctx)
	if _, err := scoped.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
		SourceID:       "src-chk",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      "bank:checking",
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-05-01",
		CoveredThrough: "2026-05-31",
		LastSyncedAt:   "2026-05-31T23:00:00Z",
		EffectiveAt:    "2026-05-31",
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("scoped RecordSyncCoverage err = %v, want ErrWriteNotPermitted", err)
	}
	if afterSync, _ := h.StateSummary(ctx); afterSync.Digest != beforeSync.Digest {
		t.Fatal("scoped RecordSyncCoverage mutated household state")
	}

	// 2. ingest-normalized-batch rejects coverageUpdate != nil (coverage-only AND posting+coverageUpdate)
	//    with denied / prohibited_evidence_minting and ZERO writes (full rollback).
	covReq := &RecordSyncCoverageRequest{
		SourceID:       "src-chk",
		Domain:         DataSourceDomainTransactions,
		TargetRef:      "bank:checking",
		Status:         SyncCoverageStatusComplete,
		CoveredFrom:    "2026-05-01",
		CoveredThrough: "2026-05-31",
		LastSyncedAt:   "2026-05-31T23:00:00Z",
		EffectiveAt:    "2026-05-31",
	}
	beforeCovOnly, _ := h.StateSummary(ctx)
	_, err = scoped.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:       "src-chk",
		DryRun:         false,
		CoverageUpdate: covReq,
		StandingAuth:   &StandingAuthContext{GrantID: "grant-f5", ActorID: "agent:bookkeeper", IdempotencyKey: "f5-cov-only"},
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonProhibitedEvidenceMinting)
	if afterCovOnly, _ := h.StateSummary(ctx); afterCovOnly.Digest != beforeCovOnly.Digest {
		t.Fatal("ingest-normalized-batch(coverage-only) mutated household state")
	}

	// Combined valid posting + coverageUpdate MUST roll back BOTH posting and coverage with zero writes.
	beforeCombo, _ := h.StateSummary(ctx)
	_, err = scoped.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:    "src-chk",
		DryRun:      false,
		EffectiveAt: "2026-05-20",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "f5-combo-tx-1",
			TargetRef:        "bank:checking",
			Status:           SourceRecordStatePosted,
			EffectiveDate:    "2026-05-20",
			Amount:           USDFromCents(-25_00),
			Payee:            "Valid Merchant",
			ObservedAt:       "2026-05-20T12:00:00Z",
		}},
		CoverageUpdate: covReq,
		StandingAuth:   &StandingAuthContext{GrantID: "grant-f5", ActorID: "agent:bookkeeper", IdempotencyKey: "f5-cov-combo"},
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonProhibitedEvidenceMinting)
	if afterCombo, _ := h.StateSummary(ctx); afterCombo.Digest != beforeCombo.Digest {
		t.Fatal("ingest-normalized-batch(posting+coverageUpdate) mutated household state instead of rolling back")
	}

	// dryRun: true runs read-only on scoped handle without standingAuth.
	dryRes, err := scoped.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID: "src-chk",
		DryRun:   true,
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "f5-dry-tx-1",
			TargetRef:        "bank:checking",
			Status:           SourceRecordStatePosted,
			EffectiveDate:    "2026-05-20",
			Amount:           USDFromCents(-25_00),
			Payee:            "Dry Merchant",
			ObservedAt:       "2026-05-20T12:00:00Z",
		}},
	})
	if err != nil || !dryRes.DryRun || dryRes.Applied {
		t.Fatalf("scoped dryRun ingest-normalized-batch = (%+v, %v), want dryRun=true applied=false", dryRes, err)
	}

	// 3. apply-merchant-rules rejects non-empty ruleIds and scope == "all" with
	//    denied / prohibited_evidence_minting and ZERO writes.
	beforeMR, _ := h.StateSummary(ctx)
	_, err = scoped.ApplyMerchantRules(ctx, MerchantRuleApplyRequest{
		Destination:  "checking",
		RuleIDs:      []string{"rule-cafe-a"},
		Scope:        "uncategorized",
		StandingAuth: &StandingAuthContext{GrantID: "grant-f5", ActorID: "agent:bookkeeper", IdempotencyKey: "f5-mr-cherrypick"},
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonProhibitedEvidenceMinting)
	if afterMR, _ := h.StateSummary(ctx); afterMR.Digest != beforeMR.Digest {
		t.Fatal("apply-merchant-rules(ruleIds) mutated household state")
	}

	_, err = scoped.ApplyMerchantRules(ctx, MerchantRuleApplyRequest{
		Destination:  "checking",
		Scope:        "all",
		StandingAuth: &StandingAuthContext{GrantID: "grant-f5", ActorID: "agent:bookkeeper", IdempotencyKey: "f5-mr-scope-all"},
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonProhibitedEvidenceMinting)
	if afterMRAll, _ := h.StateSummary(ctx); afterMRAll.Digest != beforeMR.Digest {
		t.Fatal("apply-merchant-rules(scope:all) mutated household state")
	}

	// 4. Manual unscoped operator retains 100% backward compatibility for coverageUpdate, ruleIds, and scope:all.
	if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:       "src-chk",
		DryRun:         false,
		CoverageUpdate: covReq,
	}); err != nil {
		t.Fatalf("manual unscoped IngestNormalizedBatch(coverageUpdate): %v", err)
	}
	if _, err := h.ApplyMerchantRules(ctx, MerchantRuleApplyRequest{
		Destination: "checking",
		RuleIDs:     []string{"rule-hardware"},
		Scope:       "all",
	}); err != nil {
		t.Fatalf("manual unscoped ApplyMerchantRules(ruleIds + scope:all): %v", err)
	}
}

func TestStandingAuthMaterialityCaseF6MultiClassIsolatedBuckets(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()
	seedStandingAuthEntities(t, h)
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(10000_00), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: StandingAuthorization{
			ID:               "grant-f6",
			Title:            "F6 Multi-Class Grant",
			AuthorizedActors: []string{"agent:bookkeeper"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassStatementIngestion:          {Single: saUSDPtr(15000_00), Cumulative: saUSDPtr(20000_00)},
				StandingAuthClassQuoteUpdate:                 {Single: saUSDPtr(5000_00), Cumulative: saUSDPtr(6000_00)},
				StandingAuthClassTransferPairing:             {Single: saUSDPtr(25_00), Cumulative: saUSDPtr(40_00)},
				StandingAuthClassMerchantRuleApplication:     {},
				StandingAuthClassReconciliationExceptionSync: {},
			},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization(grant-f6): %v", err)
	}

	// Seed a second narrow grant permitting ONLY reconciliation_exception_sync.
	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: StandingAuthorization{
			ID:               "grant-exc-only",
			Title:            "Exception Sync Only Grant",
			AuthorizedActors: []string{"agent:bookkeeper"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassReconciliationExceptionSync: {},
			},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization(grant-exc-only): %v", err)
	}

	// Seed data source for ingest-normalized-batch.
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		EffectiveAt: "2026-05-01",
		Payload: DataSource{
			ID:               "src-f6-bank",
			Name:             "F6 Checking Feed",
			Kind:             DataSourceKindAggregator,
			SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
			ValuationPolicy:  ValuationPolicyObserved,
			Bindings: []AccountSourceBinding{{
				TargetRef:         "bank:checking",
				BankAccountKind:   "deposit",
				ExternalAccountID: "ext-f6-chk",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource: %v", err)
	}

	// Seed taxable brokerage with 100 VTI + 50 VXUS + $5,000 cash.
	brok, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "taxable-f6",
			Name:        "F6 Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-01",
			Balance:     KnownBalance(USDFromCents(33000_00)),
			Holdings: []InvestmentHolding{
				{Name: "Cash", Value: USDFromCents(5000_00), AssetClass: RebalancingHoldingsAssetClassKindCash},
				{Name: "VTI", Symbol: "VTI", Value: USDFromCents(25000_00), AssetClass: RebalancingHoldingsAssetClassKindUsEquity, CostBasis: saUSDPtr(20000_00), Lot: &BrokerageLot{ID: "lot-vti", Acquired: "2025-01-10", Shares: 100}},
				{Name: "VXUS", Symbol: "VXUS", Value: USDFromCents(3000_00), AssetClass: RebalancingHoldingsAssetClassKindUsEquity, CostBasis: saUSDPtr(2800_00), Lot: &BrokerageLot{ID: "lot-vxus", Acquired: "2025-01-10", Shares: 50}},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	// Seed prior quote for VTI ONLY (VXUS has NO prior quote -> first quote must return materiality_impact_unknown!).
	if _, err := h.SaveQuotes(ctx, []QuoteObservation{{
		Symbol: "VTI",
		Price:  mustParseUnitPrice(t, "250.00"),
		AsOf:   time.Date(2026, 6, 1, 20, 0, 0, 0, time.UTC),
		Source: "seed",
	}}); err != nil {
		t.Fatalf("SaveQuotes(seed VTI): %v", err)
	}

	// Seed EUR 10,000 native cash account + prior EUR/USD 1.10 ($11,000.00).
	if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
		Accounts: []CurrencyAccount{{ID: "eu-cash", Date: "2026-05-01", Opening: CurrencyAmount{Currency: "EUR", Amount: "10000.00"}}},
	}); err != nil {
		t.Fatalf("SaveCurrencyBudgetRecords: %v", err)
	}
	if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
		Rates: []StatementQuote{{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.10", Date: "2026-05-01", Source: "ecb"}},
	}); err != nil {
		t.Fatalf("SaveExchangeRates(seed): %v", err)
	}

	scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope: %v", err)
	}
	sa := func(key string) *StandingAuthContext {
		return &StandingAuthContext{GrantID: "grant-f6", ActorID: "agent:bookkeeper", IdempotencyKey: key}
	}

	// -------------------------------------------------------------------------
	// 1. statement_ingestion: import-bank-statement ($12,000 ok, replay $0, $16,000 single breach rollback)
	// -------------------------------------------------------------------------
	bankMap := &BankCSVMapping{
		Currency:        "USD",
		DateFormat:      "YYYY-MM-DD",
		DateColumn:      "Date",
		PayeeColumn:     "Payee",
		AmountColumn:    "Amount",
		ReferenceColumn: "Ref",
	}
	stmt12k := BankStatementRequest{
		BankID:       "110",
		AccountID:    "0001",
		Destination:  "checking",
		CSVMapping:   bankMap,
		Statement:    "Date,Payee,Amount,Ref\n2026-06-01,Payroll,12000.00,PAY-12K\n",
		StandingAuth: sa("f6-bank-12k"),
	}
	if _, err := scoped.ImportBankStatement(ctx, stmt12k); err != nil {
		t.Fatalf("ImportBankStatement($12k): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassStatementIngestion, "2026-06"); got != 12000_00 {
		t.Fatalf("statement_ingestion bucket = %d, want 1200000", got)
	}
	// Idempotent replay with NEW idempotencyKey records $0.00!
	stmt12kReplayNew := stmt12k
	stmt12kReplayNew.StandingAuth = sa("f6-bank-12k-replay-new")
	if _, err := scoped.ImportBankStatement(ctx, stmt12kReplayNew); err != nil {
		t.Fatalf("ImportBankStatement(replay new key): %v", err)
	}
	// Idempotent replay with SAME idempotencyKey preserves original receipt cleanly!
	if _, err := scoped.ImportBankStatement(ctx, stmt12k); err != nil {
		t.Fatalf("ImportBankStatement(replay same key): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassStatementIngestion, "2026-06"); got != 12000_00 {
		t.Fatalf("statement_ingestion bucket after replays = %d, want 1200000", got)
	}
	// Single-op breach ($16,000 > $15,000) rolls back completely!
	beforeBreach, _ := h.StateSummary(ctx)
	_, err = scoped.ImportBankStatement(ctx, BankStatementRequest{
		BankID:       "110",
		AccountID:    "0001",
		Destination:  "checking",
		CSVMapping:   bankMap,
		Statement:    "Date,Payee,Amount,Ref\n2026-06-02,Bonus,16000.00,PAY-16K\n",
		StandingAuth: sa("f6-bank-16k"),
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonExceedsSingleOpMateriality)
	if afterBreach, _ := h.StateSummary(ctx); afterBreach.Digest != beforeBreach.Digest {
		t.Fatal("ImportBankStatement single breach did not roll back")
	}

	// -------------------------------------------------------------------------
	// 2. statement_ingestion: import-brokerage-statement ($3,000 ok -> cumulative $15,000, replay $0, $6,000 cumulative breach rollback)
	// -------------------------------------------------------------------------
	brokMap := &BrokerageCSVMapping{
		Currency:        "USD",
		DateFormat:      "YYYY-MM-DD",
		DateColumn:      "Date",
		ActionColumn:    "Action",
		AmountColumn:    "Amount",
		AmountFormat:    "currency",
		ReferenceColumn: "Ref",
	}
	brokRes, err := scoped.ImportBrokerageStatement(ctx, BrokerageStatementRequest{
		Account:      brok.Account.ID,
		Revision:     brok.Revision,
		CSVMapping:   brokMap,
		Statement:    "Date,Action,Amount,Ref\n2026-06-02,interest,$3000.00,INT-3K\n",
		StandingAuth: sa("f6-brok-3k"),
	})
	if err != nil {
		t.Fatalf("ImportBrokerageStatement($3k): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassStatementIngestion, "2026-06"); got != 15000_00 {
		t.Fatalf("statement_ingestion bucket after brokerage = %d, want 1500000", got)
	}
	// Replay of brokerage statement -> $0.00
	if _, err := scoped.ImportBrokerageStatement(ctx, BrokerageStatementRequest{
		Account:      brok.Account.ID,
		Revision:     brokRes.Revision,
		CSVMapping:   brokMap,
		Statement:    "Date,Action,Amount,Ref\n2026-06-02,interest,$3000.00,INT-3K\n",
		StandingAuth: sa("f6-brok-3k-replay"),
	}); err != nil {
		t.Fatalf("ImportBrokerageStatement(replay): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassStatementIngestion, "2026-06"); got != 15000_00 {
		t.Fatalf("statement_ingestion bucket after brokerage replay = %d, want 1500000", got)
	}
	// Cumulative breach ($6,000 -> $21,000 > $20,000) rolls back!
	beforeBrokBreach, _ := h.StateSummary(ctx)
	_, err = scoped.ImportBrokerageStatement(ctx, BrokerageStatementRequest{
		Account:      brok.Account.ID,
		Revision:     brokRes.Revision,
		CSVMapping:   brokMap,
		Statement:    "Date,Action,Amount,Ref\n2026-06-03,interest,$6000.00,INT-6K\n",
		StandingAuth: sa("f6-brok-6k"),
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonExceedsCumulativeMateriality)
	if afterBrokBreach, _ := h.StateSummary(ctx); afterBrokBreach.Digest != beforeBrokBreach.Digest {
		t.Fatal("ImportBrokerageStatement cumulative breach did not roll back")
	}

	// -------------------------------------------------------------------------
	// 3. statement_ingestion: ingest-normalized-batch ($2,000 ok -> cumulative $17,000, offsetting $3,900 cumulative breach rollback)
	// -------------------------------------------------------------------------
	normReq := IngestNormalizedBatchRequest{
		SourceID:    "src-f6-bank",
		DryRun:      false,
		EffectiveAt: "2026-06-03",
		BankTransactions: []NormalizedBankTransaction{{
			ExternalRecordID: "f6-norm-2k",
			TargetRef:        "bank:checking",
			Status:           SourceRecordStatePosted,
			EffectiveDate:    "2026-06-03",
			Amount:           USDFromCents(2000_00),
			Payee:            "Client Invoice",
			ObservedAt:       "2026-06-03T12:00:00Z",
		}},
		StandingAuth: sa("f6-norm-2k"),
	}
	if _, err := scoped.IngestNormalizedBatch(ctx, normReq); err != nil {
		t.Fatalf("IngestNormalizedBatch($2k): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassStatementIngestion, "2026-06"); got != 17000_00 {
		t.Fatalf("statement_ingestion bucket after norm ingest = %d, want 1700000", got)
	}
	// Replay -> $0.00
	normReplay := normReq
	normReplay.StandingAuth = sa("f6-norm-2k-replay")
	if _, err := scoped.IngestNormalizedBatch(ctx, normReplay); err != nil {
		t.Fatalf("IngestNormalizedBatch(replay): %v", err)
	}
	// Offsetting +$2,000 and -$1,900 (net $100, gross $3,900 -> $17,000 + $3,900 = $20,900 > $20,000) MUST fail closed!
	beforeOffset, _ := h.StateSummary(ctx)
	_, err = scoped.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
		SourceID:    "src-f6-bank",
		DryRun:      false,
		EffectiveAt: "2026-06-04",
		BankTransactions: []NormalizedBankTransaction{
			{ExternalRecordID: "f6-off-1", TargetRef: "bank:checking", Status: SourceRecordStatePosted, EffectiveDate: "2026-06-04", Amount: USDFromCents(2000_00), Payee: "Offset In", ObservedAt: "2026-06-04T12:00:00Z"},
			{ExternalRecordID: "f6-off-2", TargetRef: "bank:checking", Status: SourceRecordStatePosted, EffectiveDate: "2026-06-04", Amount: USDFromCents(-1900_00), Payee: "Offset Out", ObservedAt: "2026-06-04T12:00:00Z"},
		},
		StandingAuth: sa("f6-norm-offset"),
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonExceedsCumulativeMateriality)
	if afterOffset, _ := h.StateSummary(ctx); afterOffset.Digest != beforeOffset.Digest {
		t.Fatal("IngestNormalizedBatch offsetting cumulative breach did not roll back")
	}

	// -------------------------------------------------------------------------
	// 4. quote_update (ISOLATED from statement_ingestion's $17,000!):
	//    save-quotes: held VTI $250->$285 ($3,500), unheld BND ($0), breach ($6,000), first quote on held VXUS (unknown rollback)
	// -------------------------------------------------------------------------
	if _, err := scoped.SaveQuotesBatch(ctx, SaveQuotesRequest{
		Items: []QuoteObservation{{
			Symbol: "VTI",
			Price:  mustParseUnitPrice(t, "285.00"),
			AsOf:   time.Date(2026, 6, 5, 10, 0, 0, 0, time.UTC),
			Source: "feed",
		}},
		StandingAuth: sa("f6-quote-vti-3500"),
	}); err != nil {
		t.Fatalf("SaveQuotesBatch(VTI $3,500): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassQuoteUpdate, "2026-06"); got != 3500_00 {
		t.Fatalf("quote_update bucket = %d, want 350000", got)
	}
	// Idempotent replay of VTI $285.00 records $0.00!
	if _, err := scoped.SaveQuotesBatch(ctx, SaveQuotesRequest{
		Items: []QuoteObservation{{
			Symbol: "VTI",
			Price:  mustParseUnitPrice(t, "285.00"),
			AsOf:   time.Date(2026, 6, 5, 10, 0, 0, 0, time.UTC),
			Source: "feed",
		}},
		StandingAuth: sa("f6-quote-vti-3500-replay"),
	}); err != nil {
		t.Fatalf("SaveQuotesBatch(VTI replay): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassQuoteUpdate, "2026-06"); got != 3500_00 {
		t.Fatalf("quote_update bucket after VTI replay = %d, want 350000", got)
	}
	// Verify statement_ingestion bucket stayed untouched at $17,000!
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassStatementIngestion, "2026-06"); got != 17000_00 {
		t.Fatalf("statement_ingestion bucket polluted by quote_update: got %d, want 1700000", got)
	}
	// Unheld BND (Q == 0) with no prior quote -> $0.00!
	if _, err := scoped.SaveQuotesBatch(ctx, SaveQuotesRequest{
		Items: []QuoteObservation{{
			Symbol: "BND",
			Price:  mustParseUnitPrice(t, "73.25"),
			AsOf:   time.Date(2026, 6, 5, 10, 0, 0, 0, time.UTC),
			Source: "feed",
		}},
		StandingAuth: sa("f6-quote-bnd-unheld"),
	}); err != nil {
		t.Fatalf("SaveQuotesBatch(unheld BND): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassQuoteUpdate, "2026-06"); got != 3500_00 {
		t.Fatalf("quote_update bucket after unheld BND = %d, want 350000", got)
	}
	// First quote on held VXUS (Q == 50, no prior quote) -> materiality_impact_unknown rollback!
	beforeVXUS, _ := h.StateSummary(ctx)
	_, err = scoped.SaveQuotesBatch(ctx, SaveQuotesRequest{
		Items: []QuoteObservation{{
			Symbol: "VXUS",
			Price:  mustParseUnitPrice(t, "62.00"),
			AsOf:   time.Date(2026, 6, 5, 10, 0, 0, 0, time.UTC),
			Source: "feed",
		}},
		StandingAuth: sa("f6-quote-vxus-first"),
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonMaterialityImpactUnknown)
	if afterVXUS, _ := h.StateSummary(ctx); afterVXUS.Digest != beforeVXUS.Digest {
		t.Fatal("first quote on held VXUS did not roll back")
	}
	// Single-op breach on VTI ($285 -> $345 => $6,000 > $5,000) -> rollback!
	beforeVTIBreach, _ := h.StateSummary(ctx)
	_, err = scoped.SaveQuotesBatch(ctx, SaveQuotesRequest{
		Items: []QuoteObservation{{
			Symbol: "VTI",
			Price:  mustParseUnitPrice(t, "345.00"),
			AsOf:   time.Date(2026, 6, 5, 11, 0, 0, 0, time.UTC),
			Source: "feed",
		}},
		StandingAuth: sa("f6-quote-vti-breach"),
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonExceedsSingleOpMateriality)
	if afterVTIBreach, _ := h.StateSummary(ctx); afterVTIBreach.Digest != beforeVTIBreach.Digest {
		t.Fatal("VTI single breach did not roll back")
	}

	// -------------------------------------------------------------------------
	// 5. quote_update: save-exchange-rates (EUR/USD 1.10 -> 1.20 on EUR 10,000 => $1,000 -> cumulative $4,500; 1.40 => $2,000 cumulative breach)
	// -------------------------------------------------------------------------
	if _, err := scoped.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
		Rates:        []StatementQuote{{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.20", Date: "2026-06-04", Source: "ecb"}},
		StandingAuth: sa("f6-fx-120"),
	}); err != nil {
		t.Fatalf("SaveExchangeRates(1.20): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassQuoteUpdate, "2026-06"); got != 4500_00 {
		t.Fatalf("quote_update bucket after FX 1.20 = %d, want 450000", got)
	}
	// Replay FX 1.20 -> $0.00
	if _, err := scoped.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
		Rates:        []StatementQuote{{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.20", Date: "2026-06-04", Source: "ecb"}},
		StandingAuth: sa("f6-fx-120-replay"),
	}); err != nil {
		t.Fatalf("SaveExchangeRates(replay): %v", err)
	}
	// FX 1.40 on 2026-06-05 -> $2,000 delta -> $4,500 + $2,000 = $6,500 > $6,000 cumulative cap -> rollback!
	beforeFXBreach, _ := h.StateSummary(ctx)
	_, err = scoped.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
		Rates:        []StatementQuote{{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.40", Date: "2026-06-05", Source: "ecb"}},
		StandingAuth: sa("f6-fx-140"),
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonExceedsCumulativeMateriality)
	if afterFXBreach, _ := h.StateSummary(ctx); afterFXBreach.Digest != beforeFXBreach.Digest {
		t.Fatal("SaveExchangeRates cumulative breach did not roll back")
	}

	// -------------------------------------------------------------------------
	// 6. transfer_pairing (ISOLATED from statement_ingestion & quote_update!):
	//    pair-bank-transfers + reconcile-household (with/without applyTransferPairing)
	// -------------------------------------------------------------------------
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "F6-XFER-OUT",
		Date:        "2026-06-02",
		Name:        "Transfer to Savings",
		Cents:       -500_00,
	})
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "savings",
		FITID:       "F6-XFER-IN",
		Date:        "2026-06-02",
		Name:        "Transfer from Checking",
		Cents:       500_00,
	})
	previewPairs, err := h.PreviewBankTransferMatches(ctx, BankTransferMatchPreviewRequest{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-05",
	})
	if err != nil || len(previewPairs.Candidates) != 1 {
		t.Fatalf("PreviewBankTransferMatches = (%+v, %v), want 1 candidate", previewPairs, err)
	}
	c0 := previewPairs.Candidates[0]
	pairReq := PairBankTransfersRequest{
		Pairs: []BankTransferPairInstruction{{
			TransferID: "f6-xfer-1",
			Debit:      BankTransferPairLegRef{Destination: c0.Debit.Destination, FITID: c0.Debit.FITID, Revision: c0.Debit.Revision},
			Credit:     BankTransferPairLegRef{Destination: c0.Credit.Destination, FITID: c0.Credit.FITID, Revision: c0.Credit.Revision},
		}},
		StandingAuth: sa("f6-pair-1"),
	}
	if _, err := scoped.PairBankTransfers(ctx, pairReq); err != nil {
		t.Fatalf("PairBankTransfers: %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassTransferPairing, "2026-06"); got != 0 {
		t.Fatalf("transfer_pairing bucket after exact-opposite pair = %d, want 0", got)
	}

	// Wire transfer with $20 fee (<= $25 single cap) via reconcile-household (applyTransferPairing: true) -> $20 recorded!
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "F6-WIRE-20",
		Date:        "2026-06-03",
		Name:        "Wire to Brokerage",
		Cents:       -1020_00,
	})
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID:        "f6-flow-1000",
		Date:      "2026-06-03",
		ToAccount: "taxable-f6",
		Amount:    USDFromCents(1000_00),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow($1000): %v", err)
	}
	boolTrue := true
	boolFalse := false
	maxFee := USDFromCents(50_00)
	if _, err := scoped.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
		Period:               DateRange{From: "2026-06-01", Through: "2026-06-05"},
		AsOf:                 "2026-06-05",
		MaxTransferFee:       &maxFee,
		ApplyTransferPairing: &boolTrue,
		ApplyMerchantRules:   &boolFalse,
		SyncExceptions:       &boolFalse,
		StandingAuth:         sa("f6-rec-wire-20"),
	}); err != nil {
		t.Fatalf("ReconcileHousehold($20 wire fee): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassTransferPairing, "2026-06"); got != 20_00 {
		t.Fatalf("transfer_pairing bucket after $20 wire fee = %d, want 2000", got)
	}
	// Idempotent replay of ReconcileHousehold after linking records $0.00!
	if _, err := scoped.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
		Period:               DateRange{From: "2026-06-01", Through: "2026-06-05"},
		AsOf:                 "2026-06-05",
		MaxTransferFee:       &maxFee,
		ApplyTransferPairing: &boolTrue,
		ApplyMerchantRules:   &boolFalse,
		SyncExceptions:       &boolFalse,
		StandingAuth:         sa("f6-rec-wire-20-replay"),
	}); err != nil {
		t.Fatalf("ReconcileHousehold($20 wire fee replay): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassTransferPairing, "2026-06"); got != 20_00 {
		t.Fatalf("transfer_pairing bucket after $20 wire fee replay = %d, want 2000", got)
	}

	// Second wire with $30 fee (> $25 single cap) -> exceeds_single_op_materiality rollback!
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "F6-WIRE-30",
		Date:        "2026-06-04",
		Name:        "Wire to Brokerage 2",
		Cents:       -2030_00,
	})
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID:        "f6-flow-2000",
		Date:      "2026-06-04",
		ToAccount: "taxable-f6",
		Amount:    USDFromCents(2000_00),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow($2000): %v", err)
	}
	beforeWireBreach, _ := h.StateSummary(ctx)
	_, err = scoped.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
		Period:               DateRange{From: "2026-06-01", Through: "2026-06-05"},
		AsOf:                 "2026-06-05",
		MaxTransferFee:       &maxFee,
		ApplyTransferPairing: &boolTrue,
		ApplyMerchantRules:   &boolFalse,
		SyncExceptions:       &boolFalse,
		StandingAuth:         sa("f6-rec-wire-30"),
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonExceedsSingleOpMateriality)
	if afterWireBreach, _ := h.StateSummary(ctx); afterWireBreach.Digest != beforeWireBreach.Digest {
		t.Fatal("ReconcileHousehold $30 wire fee breach did not roll back")
	}

	// ReconcileHousehold with applyTransferPairing: false uses reconciliation_exception_sync on grant-exc-only;
	// enabling applyTransferPairing: true on grant-exc-only fails closed with operation_class_not_permitted!
	if _, err := scoped.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
		Period:               DateRange{From: "2026-06-01", Through: "2026-06-05"},
		AsOf:                 "2026-06-05",
		ApplyTransferPairing: &boolFalse,
		ApplyMerchantRules:   &boolFalse,
		SyncExceptions:       &boolTrue,
		StandingAuth:         &StandingAuthContext{GrantID: "grant-exc-only", ActorID: "agent:bookkeeper", IdempotencyKey: "f6-exc-only-ok"},
	}); err != nil {
		t.Fatalf("ReconcileHousehold(grant-exc-only, applyTransferPairing:false): %v", err)
	}
	_, err = scoped.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
		Period:               DateRange{From: "2026-06-01", Through: "2026-06-05"},
		AsOf:                 "2026-06-05",
		ApplyTransferPairing: &boolTrue,
		ApplyMerchantRules:   &boolFalse,
		SyncExceptions:       &boolTrue,
		StandingAuth:         &StandingAuthContext{GrantID: "grant-exc-only", ActorID: "agent:bookkeeper", IdempotencyKey: "f6-exc-only-deny"},
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonOperationClassNotPermitted)

	// -------------------------------------------------------------------------
	// 7. Host-scope boundary checks across unscoped+standingAuth and scoped+nil
	// -------------------------------------------------------------------------
	_, err = h.SaveQuotesBatch(ctx, SaveQuotesRequest{
		Items:        []QuoteObservation{{Symbol: "BND", Price: mustParseUnitPrice(t, "73.25"), AsOf: time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC), Source: "feed"}},
		StandingAuth: sa("unscoped-with-sa"),
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonScopeRequired)

	_, err = scoped.SaveQuotes(ctx, []QuoteObservation{{Symbol: "BND", Price: mustParseUnitPrice(t, "73.25"), AsOf: time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC), Source: "feed"}})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonScopeRequired)

	// Future date > authEvalDate fails closed with evaluation_date_exceeds_host_clock
	_, err = scoped.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
		Rates:        []StatementQuote{{BaseCurrency: "GBP", QuoteCurrency: "USD", Rate: "1.27", Date: "2026-06-10", Source: "boe"}},
		StandingAuth: sa("f6-future-fx"),
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonEvaluationDateExceedsHostClock)

	// Stale expectedSnapshotDigest fails closed with ErrRevisionConflict / snapshot_digest_mismatch
	_, err = scoped.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
		Rates: []StatementQuote{{BaseCurrency: "GBP", QuoteCurrency: "USD", Rate: "1.27", Date: "2026-06-05", Source: "boe"}},
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f6",
			ActorID:                "agent:bookkeeper",
			ExpectedSnapshotDigest: strings.Repeat("0", 64),
			IdempotencyKey:         "f6-stale-digest",
		},
	})
	assertStandingAuthError(t, err, ErrRevisionConflict, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonSnapshotDigestMismatch)

	// Verify final isolated buckets did not leak across classes!
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassStatementIngestion, "2026-06"); got != 17000_00 {
		t.Fatalf("final statement_ingestion bucket = %d, want 1700000", got)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassQuoteUpdate, "2026-06"); got != 4500_00 {
		t.Fatalf("final quote_update bucket = %d, want 450000", got)
	}
	if got := mustBucketSum(t, h, "grant-f6", StandingAuthClassTransferPairing, "2026-06"); got != 20_00 {
		t.Fatalf("final transfer_pairing bucket = %d, want 2000", got)
	}

	// -------------------------------------------------------------------------
	// 8. Unknown bank balance (no opening cash + no ledger balance) fails closed
	//    with materiality_impact_unknown and full rollback on:
	//    (a) first ImportBankStatement on checking,
	//    (b) subsequent ImportBankStatement on already-unknown checking, and
	//    (c) PairBankTransfers on already-unknown checking + savings.
	//    Also verify SaveExchangeRates maps native-budget accounts cleanly for
	//    PermittedAccounts scoping.
	// -------------------------------------------------------------------------
	hUnk, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore(hUnk): %v", err)
	}
	defer hUnk.Close()
	seedStandingAuthEntities(t, hUnk)
	if _, err := hUnk.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: StandingAuthorization{
			ID:               "grant-unk",
			Title:            "Unknown Balance Test Grant",
			AuthorizedActors: []string{"agent:bookkeeper"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassStatementIngestion: {Single: saUSDPtr(15000_00), Cumulative: saUSDPtr(50000_00)},
				StandingAuthClassTransferPairing:    {Single: saUSDPtr(250_00), Cumulative: saUSDPtr(500_00)},
			},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization(grant-unk): %v", err)
	}
	scopedUnk, err := hUnk.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope(hUnk): %v", err)
	}
	beforeUnk, _ := hUnk.StateSummary(ctx)
	_, err = scopedUnk.ImportBankStatement(ctx, BankStatementRequest{
		BankID:       "110",
		AccountID:    "0001",
		Destination:  "checking",
		CSVMapping:   bankMap,
		Statement:    "Date,Payee,Amount,Ref\n2026-06-01,Coffee,-5.00,COF-1\n",
		StandingAuth: &StandingAuthContext{GrantID: "grant-unk", ActorID: "agent:bookkeeper", IdempotencyKey: "unk-bank-1"},
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonMaterialityImpactUnknown)
	if afterUnk, _ := hUnk.StateSummary(ctx); afterUnk.Digest != beforeUnk.Digest {
		t.Fatal("unknown bank balance ImportBankStatement did not roll back")
	}

	// Seed pre-existing unknown-balance accounts checking & savings, then verify
	// both subsequent ImportBankStatement and PairBankTransfers fail closed with
	// materiality_impact_unknown (even though preBS == postBS on unknown accounts).
	seedCrossAccountBankPosting(t, ctx, hUnk, budget.BankPosting{
		Destination: "checking",
		FITID:       "UNK-XFER-OUT",
		Date:        "2026-06-01",
		Name:        "Transfer to Savings",
		Cents:       -100_00,
	})
	seedCrossAccountBankPosting(t, ctx, hUnk, budget.BankPosting{
		Destination: "savings",
		FITID:       "UNK-XFER-IN",
		Date:        "2026-06-01",
		Name:        "Transfer from Checking",
		Cents:       100_00,
	})
	beforeUnk2, _ := hUnk.StateSummary(ctx)
	_, err = scopedUnk.ImportBankStatement(ctx, BankStatementRequest{
		BankID:       "bank-checking",
		AccountID:    "acct-checking",
		Destination:  "checking",
		CSVMapping:   bankMap,
		Statement:    "Date,Payee,Amount,Ref\n2026-06-02,Tea,-4.50,TEA-1\n",
		StandingAuth: &StandingAuthContext{GrantID: "grant-unk", ActorID: "agent:bookkeeper", IdempotencyKey: "unk-bank-2"},
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonMaterialityImpactUnknown)
	if afterUnk2, _ := hUnk.StateSummary(ctx); afterUnk2.Digest != beforeUnk2.Digest {
		t.Fatal("already-unknown checking ImportBankStatement did not roll back")
	}

	unkPairs, err := hUnk.PreviewBankTransferMatches(ctx, BankTransferMatchPreviewRequest{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-05",
	})
	if err != nil || len(unkPairs.Candidates) != 1 {
		t.Fatalf("PreviewBankTransferMatches(hUnk) = (%+v, %v), want 1 candidate", unkPairs, err)
	}
	uc0 := unkPairs.Candidates[0]
	beforeUnkPair, _ := hUnk.StateSummary(ctx)
	_, err = scopedUnk.PairBankTransfers(ctx, PairBankTransfersRequest{
		Pairs: []BankTransferPairInstruction{{
			TransferID: "unk-xfer-1",
			Debit:      BankTransferPairLegRef{Destination: uc0.Debit.Destination, FITID: uc0.Debit.FITID, Revision: uc0.Debit.Revision},
			Credit:     BankTransferPairLegRef{Destination: uc0.Credit.Destination, FITID: uc0.Credit.FITID, Revision: uc0.Credit.Revision},
		}},
		StandingAuth: &StandingAuthContext{GrantID: "grant-unk", ActorID: "agent:bookkeeper", IdempotencyKey: "unk-pair-1"},
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonMaterialityImpactUnknown)
	if afterUnkPair, _ := hUnk.StateSummary(ctx); afterUnkPair.Digest != beforeUnkPair.Digest {
		t.Fatal("unknown-balance PairBankTransfers did not roll back")
	}

	// Verify SaveExchangeRates maps native-budget account ("bank:eu-cash") accurately
	// for PermittedAccounts enforcement.
	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: StandingAuthorization{
			ID:                "grant-fx-eu-only",
			Title:             "FX Grant Scoped to EU Cash",
			AuthorizedActors:  []string{"agent:bookkeeper"},
			PermittedAccounts: []SourceTargetRef{"bank:eu-cash"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassQuoteUpdate: {Single: saUSDPtr(5000_00), Cumulative: saUSDPtr(10000_00)},
			},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization(grant-fx-eu-only): %v", err)
	}
	if _, err := scoped.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
		Rates:        []StatementQuote{{BaseCurrency: "EUR", QuoteCurrency: "USD", Rate: "1.21", Date: "2026-06-05", Source: "ecb"}},
		StandingAuth: &StandingAuthContext{GrantID: "grant-fx-eu-only", ActorID: "agent:bookkeeper", IdempotencyKey: "f6-fx-scoped-eu"},
	}); err != nil {
		t.Fatalf("SaveExchangeRates(scoped bank:eu-cash): %v", err)
	}
	if got := mustBucketSum(t, h, "grant-fx-eu-only", StandingAuthClassQuoteUpdate, "2026-06"); got != 100_00 {
		t.Fatalf("grant-fx-eu-only quote_update bucket = %d, want 10000 ($100.00)", got)
	}
}

// TestReconcileHouseholdDefaultFlagsMerchantRuleScopeInvariance verifies
// Principal Architect Review 5: reconcile-household with default flags MUST NOT
// widen merchant-rule scope beyond what apply-merchant-rules with empty ruleIds
// and scope: "uncategorized" permits.
func TestReconcileHouseholdDefaultFlagsMerchantRuleScopeInvariance(t *testing.T) {
	ctx := context.Background()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()
	seedStandingAuthEntities(t, h)

	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: StandingAuthorization{
			ID:               "grant-r5",
			Title:            "Review 5 Reconcile Grant",
			AuthorizedActors: []string{"agent:bookkeeper"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassTransferPairing:             {Single: saUSDPtr(25_00), Cumulative: saUSDPtr(50_00)},
				StandingAuthClassMerchantRuleApplication:     {},
				StandingAuthClassReconciliationExceptionSync: {},
			},
			CumulativePeriod:  StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-04-01",
			ExpiresAt:         "2026-06-30",
			ProhibitedActions: StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-alex"},
		},
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization: %v", err)
	}

	// (a) Manually attributed purchase (scope: "all" would overwrite -> MUST stay "home-repair").
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "R5-MANUAL",
		Date:        "2026-05-10",
		Name:        "Ace Hardware",
		Cents:       -5500,
		Allocations: []budget.PostingAllocation{{Category: "home-repair", Cents: 5500}},
	})
	// (b) Previously rule-attributed purchase (scope: "rule_attributed" would overwrite -> MUST stay "old-groceries").
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination:          "checking",
		FITID:                "R5-RULE-PRIOR",
		Date:                 "2026-05-11",
		Name:                 "Fresh Market",
		Cents:                -8200,
		Allocations:          []budget.PostingAllocation{{Category: "old-groceries", Cents: 8200}},
		MerchantRuleID:       "rule-market",
		MerchantRuleRevision: "old-rev",
	})
	// (c) Uncategorized purchase matching TWO enabled rules (non-empty ruleIds would bypass Gate 7 conflict -> MUST remain uncategorized).
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "R5-CONFLICT",
		Date:        "2026-05-12",
		Name:        "Corner Cafe",
		Cents:       -1450,
	})
	// (d) Unambiguous uncategorized purchase matching ONE enabled rule (ONLY this posting may be categorized).
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "checking",
		FITID:       "R5-UNAMBIG",
		Date:        "2026-05-13",
		Name:        "Metro Transit",
		Cents:       -3200,
	})

	for _, r := range []MerchantRule{
		{ID: "rule-ace", Destination: "checking", PayeeContains: "Ace Hardware", Category: "shopping"},
		{ID: "rule-market", Destination: "checking", PayeeContains: "Fresh Market", Category: "groceries"},
		{ID: "rule-cafe-1", Destination: "checking", PayeeContains: "Corner Cafe", Category: "dining"},
		{ID: "rule-cafe-2", Destination: "checking", PayeeContains: "Corner Cafe", Category: "coffee"},
		{ID: "rule-transit", Destination: "checking", PayeeContains: "Metro Transit", Category: "transit"},
	} {
		if _, err := h.SaveMerchantRule(ctx, r); err != nil {
			t.Fatalf("SaveMerchantRule(%s): %v", r.ID, err)
		}
	}

	scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID:     "agent:bookkeeper",
		EvalInstant: func() time.Time { return time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope: %v", err)
	}

	// Run reconcile-household with DEFAULT flags (ApplyMerchantRules == nil, ApplyTransferPairing == nil, SyncExceptions == nil).
	recRes, err := scoped.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
		Period:       DateRange{From: "2026-05-01", Through: "2026-05-31"},
		AsOf:         "2026-06-05",
		StandingAuth: &StandingAuthContext{GrantID: "grant-r5", ActorID: "agent:bookkeeper", IdempotencyKey: "r5-default"},
	})
	if err != nil {
		t.Fatalf("ReconcileHousehold(default flags): %v", err)
	}
	if recRes.MerchantRulesApplied != 1 {
		t.Fatalf("MerchantRulesApplied = %d, want 1 (only R5-UNAMBIG)", recRes.MerchantRulesApplied)
	}
	if recRes.MerchantRuleConflicts != 1 {
		t.Fatalf("MerchantRuleConflicts = %d, want 1 (R5-CONFLICT)", recRes.MerchantRuleConflicts)
	}

	// Verify exact posting allocations on all 4 postings.
	var byFITID map[string]budget.BankPosting
	if err := h.db.View(ctx, func(tx household.Reader) error {
		plan, pErr := budget.Records(ctx, tx)
		if pErr != nil {
			return pErr
		}
		byFITID = make(map[string]budget.BankPosting, len(plan.BankPostings))
		for _, p := range plan.BankPostings {
			byFITID[p.FITID] = p
		}
		return nil
	}); err != nil {
		t.Fatalf("read postings: %v", err)
	}

	if got := byFITID["R5-MANUAL"].Allocations; len(got) != 1 || got[0].Category != "home-repair" || byFITID["R5-MANUAL"].MerchantRuleID != "" {
		t.Fatalf("manual attribution was widened/overwritten: %+v", byFITID["R5-MANUAL"])
	}
	if got := byFITID["R5-RULE-PRIOR"].Allocations; len(got) != 1 || got[0].Category != "old-groceries" || byFITID["R5-RULE-PRIOR"].MerchantRuleRevision != "old-rev" {
		t.Fatalf("prior rule_attributed posting was widened/overwritten: %+v", byFITID["R5-RULE-PRIOR"])
	}
	if got := byFITID["R5-CONFLICT"].Allocations; len(got) != 0 {
		t.Fatalf("conflicting posting was unexpectedly categorized: %+v", byFITID["R5-CONFLICT"])
	}
	if got := byFITID["R5-UNAMBIG"].Allocations; len(got) != 1 || got[0].Category != "transit" || byFITID["R5-UNAMBIG"].MerchantRuleID != "rule-transit" {
		t.Fatalf("unambiguous uncategorized posting not categorized as transit: %+v", byFITID["R5-UNAMBIG"])
	}

	// Verify Gate 7 merchant_rule_conflict finding remains active!
	foundConflict := false
	for _, f := range recRes.Completeness.Findings {
		if f.Category == "merchant_rule_conflict" || strings.Contains(f.Fingerprint, "merchant_rule_conflict") {
			foundConflict = true
			break
		}
	}
	if !foundConflict {
		t.Fatalf("expected Gate 7 merchant_rule_conflict finding to remain active, got %+v", recRes.Completeness.Findings)
	}
}
