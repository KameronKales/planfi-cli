package planning

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
)

// seedCaseF1Household seeds the exact Case F1 synthetic household for 2026-05
// (PRD v5 Section 5, ADR-0007 INV-0007-05):
//   - Checking (bank:checking): reconciled through 2026-05-31 at $12,345.67
//   - Brokerage (account:brok-1): valued on 2026-05-31 at $87,654.33 (VTI + cash) with fresh quote
//   - Credit card (card:visa): reconciled through 2026-05-31 at -$1,234.56
//   - Exact-cent Net Worth = $12,345.67 + $87,654.33 - $1,234.56 = $98,765.44 (9,876,544 cents)
//   - Human/unscoped SyncCoverage established through 2026-05-31
//   - ClosePolicy: America/New_York, earliestEligibleDay=2, targetCloseDay=5, escalationDay=10
//   - StandingAuthorization: grant-f1 for agent:closer with monthly_close & reconciliation_exception_sync
func seedAutonomousCloseCaseF1Household(t *testing.T, withPolicy bool, withCoverage bool, withBankReconciliation bool) (*Household, *recordingSpyStore) {
	t.Helper()
	ctx := t.Context()
	spy := newRecordingSpyStore(memory.New())
	h := &Household{db: spy}
	seedStandingAuthEntities(t, h)

	// 1. Budget month 2026-05 reconciled (checking cash = $12,345.67; credit card register contributes -$1,234.56).
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(12345_67), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(12345_67), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}

	// 2. Bank checking register (bank:checking) closing at $12,345.67 on 2026-05-31.
	if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
		BankID:      "100",
		AccountID:   "chk-001",
		Destination: "checking",
		CSVMapping: &BankCSVMapping{
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			AmountColumn:    "Amount",
			ReferenceColumn: "Ref",
		},
		Statement: "Date,Payee,Amount,Ref\n2026-05-15,Payroll Deposit,12345.67,PAY-202605\n",
	}); err != nil {
		t.Fatalf("ImportBankStatement(checking): %v", err)
	}
	if withBankReconciliation {
		chkClose := USDFromCents(12345_67)
		if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
			Destination: "checking",
			Date:        "2026-05-31",
			Opening:     &DatedCash{Date: "2026-05-01", Amount: USDFromCents(0)},
			BankClose:   &chkClose,
		}); err != nil {
			t.Fatalf("FinishBankReconciliation(checking): %v", err)
		}
	}

	// 3. Credit card (card:visa) + card statement + card register closing at -$1,234.56 on 2026-05-31.
	if _, err := h.SaveCard(ctx, SaveCardRequest{
		ID:         "visa",
		Name:       "Primary Visa",
		ClosingDay: 25,
		PaymentDay: 20,
	}); err != nil {
		t.Fatalf("SaveCard(visa): %v", err)
	}
	if _, err := h.SaveCardStatement(ctx, SaveCardStatementRequest{
		CardID:       "visa",
		PaymentMonth: "2026-06",
		Amount:       USDFromCents(1234_56),
	}); err != nil {
		t.Fatalf("SaveCardStatement(visa): %v", err)
	}
	seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
		Destination: "visa",
		FITID:       "VISA-202605-1",
		Date:        "2026-05-20",
		Name:        "Grocery Market",
		Cents:       -1234_56,
		CreditCard:  true,
		Allocations: []budget.PostingAllocation{{Category: "groceries", Cents: -1234_56}},
	})
	visaClose := USDFromCents(-1234_56)
	if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
		Destination: "visa",
		Date:        "2026-05-31",
		Opening:     &DatedCash{Date: "2026-05-01", Amount: USDFromCents(0)},
		BankClose:   &visaClose,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation(visa): %v", err)
	}

	// 4. Brokerage account (account:brok-1) valued at $87,654.33 on 2026-05-31 + fresh VTI quote.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-1",
			Name:        "Primary Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-31",
			Balance:     KnownBalance(USDFromCents(87654_33)),
			Holdings: []InvestmentHolding{
				{
					Name:       "Vanguard Total Stock ETF",
					Symbol:     "VTI",
					Value:      USDFromCents(80000_00),
					AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
				},
				{
					Name:       "Settlement Cash",
					Value:      USDFromCents(7654_33),
					AssetClass: RebalancingHoldingsAssetClassKindCash,
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []QuoteObservation{{
		Symbol: "VTI",
		Price:  mustParseUnitPrice(t, "250.00"),
		AsOf:   time.Date(2026, 5, 29, 20, 0, 0, 0, time.UTC),
		Source: "synthetic",
	}}); err != nil {
		t.Fatalf("SaveQuotes(VTI): %v", err)
	}

	// 5. DataSource bindings + human/unscoped SyncCoverage for May 2026.
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		EffectiveAt: "2026-05-01",
		Payload: DataSource{
			ID:               "src-f1-bank",
			Name:             "F1 Bank & Card Feed",
			Kind:             DataSourceKindAggregator,
			SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
			ValuationPolicy:  ValuationPolicyObserved,
			Bindings: []AccountSourceBinding{
				{
					TargetRef:         "bank:checking",
					BankAccountKind:   "deposit",
					ExternalAccountID: "ext-chk",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
				},
				{
					TargetRef:         "card:visa",
					ExternalAccountID: "ext-visa",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource(bank): %v", err)
	}
	if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
		EffectiveAt: "2026-05-01",
		Payload: DataSource{
			ID:               "src-f1-brok",
			Name:             "F1 Brokerage Feed",
			Kind:             DataSourceKindAggregator,
			SupportedDomains: []DataSourceDomain{DataSourceDomainHoldings},
			ValuationPolicy:  ValuationPolicyObserved,
			Bindings: []AccountSourceBinding{{
				TargetRef:         "account:brok-1",
				ExternalAccountID: "ext-brok",
				SupportedDomains:  []DataSourceDomain{DataSourceDomainHoldings},
				DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainHoldings: 10},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource(brok): %v", err)
	}
	if withCoverage {
		for _, cov := range []RecordSyncCoverageRequest{
			{
				SourceID:       "src-f1-bank",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      "bank:checking",
				Status:         SyncCoverageStatusComplete,
				CoveredFrom:    "2026-05-01",
				CoveredThrough: "2026-05-31",
				LastSyncedAt:   "2026-05-31T23:30:00Z",
				EffectiveAt:    "2026-05-31",
			},
			{
				SourceID:       "src-f1-bank",
				Domain:         DataSourceDomainTransactions,
				TargetRef:      "card:visa",
				Status:         SyncCoverageStatusComplete,
				CoveredFrom:    "2026-05-01",
				CoveredThrough: "2026-05-31",
				LastSyncedAt:   "2026-05-31T23:30:00Z",
				EffectiveAt:    "2026-05-31",
			},
			{
				SourceID:       "src-f1-brok",
				Domain:         DataSourceDomainHoldings,
				TargetRef:      "account:brok-1",
				Status:         SyncCoverageStatusComplete,
				CoveredFrom:    "2026-05-01",
				CoveredThrough: "2026-05-31",
				LastSyncedAt:   "2026-05-31T23:30:00Z",
				EffectiveAt:    "2026-05-31",
			},
		} {
			if _, err := h.RecordSyncCoverage(ctx, cov); err != nil {
				t.Fatalf("RecordSyncCoverage(%s): %v", cov.TargetRef, err)
			}
		}
	}

	// 6. ClosePolicy (America/New_York, 2 / 5 / 10).
	if withPolicy {
		if _, err := h.SaveClosePolicy(ctx, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC), SaveClosePolicyRequest{
			EffectiveAt: "2026-05-01",
			Payload: ClosePolicy{
				ReportingTimezone:            "America/New_York",
				EarliestEligibleDay:          2,
				TargetCloseDay:               5,
				EscalationDay:                10,
				RequireFinancialCompleteness: true,
				AllowAuthorizedExceptions:    true,
				QuoteMaxAgeDays:              7,
			},
		}); err != nil {
			t.Fatalf("SaveClosePolicy: %v", err)
		}
	}

	// 7. StandingAuthorization grant-f1 (monthly_close + reconciliation_exception_sync).
	if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-04-01",
		Payload: StandingAuthorization{
			ID:               "grant-f1",
			Title:            "Autonomous Monthly Close Grant",
			AuthorizedActors: []string{"agent:closer"},
			Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
				StandingAuthClassMonthlyClose:                {},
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

	return h, spy
}

func TestAutonomousCloseMonthCaseF1TimezoneCutoffIdempotencyAndExactCents(t *testing.T) {
	ctx := t.Context()
	h, spy := seedAutonomousCloseCaseF1Household(t, true, true, true)

	// 1. Host clock 2026-06-02T01:30:00Z -> America/New_York (UTC-4) = 2026-06-01T21:30:00-04:00 -> 2026-06-01 (not_yet_eligible).
	var earlyClockCalls atomic.Int32
	scopedEarly, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID: "agent:closer",
		EvalInstant: func() time.Time {
			earlyClockCalls.Add(1)
			return time.Date(2026, 6, 2, 1, 30, 0, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope(early): %v", err)
	}

	// Unscoped MonthlyCloseStatus with asOfInstant resolves to 2026-06-01 in America/New_York.
	earlyStatus, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:            "2026-05",
		AsOfInstant:      "2026-06-02T01:30:00Z",
		ApplyClosePolicy: true,
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(early asOfInstant): %v", err)
	}
	if earlyStatus.ResolvedAsOf != "2026-06-01" || earlyStatus.AsOf != "2026-06-01" || earlyStatus.ResolvedReportingTimezone != "America/New_York" {
		t.Fatalf("early resolution = (%s, %s, %s), want 2026-06-01 in America/New_York", earlyStatus.AsOf, earlyStatus.ResolvedAsOf, earlyStatus.ResolvedReportingTimezone)
	}
	if earlyStatus.SLOStatus != MonthlyCloseSLOStatusNotYetEligible || earlyStatus.CloseSLO == nil || earlyStatus.CloseSLO.SLOStatus != MonthlyCloseSLOStatusNotYetEligible || earlyStatus.CloseSLO.EligibleToClose {
		t.Fatalf("early SLO = status:%q summary:%+v, want not_yet_eligible", earlyStatus.SLOStatus, earlyStatus.CloseSLO)
	}
	if earlyStatus.Status != MonthlyCloseStatusOpen || earlyStatus.CanClose {
		t.Fatalf("early status = (%q, canClose=%t), want open/false", earlyStatus.Status, earlyStatus.CanClose)
	}
	if len(earlyStatus.Blockers) == 0 || earlyStatus.Blockers[0] != monthlyCloseBlockerBeforeEarliestEligible {
		t.Fatalf("early blockers = %v, want %q", earlyStatus.Blockers, monthlyCloseBlockerBeforeEarliestEligible)
	}

	// Scoped MonthlyCloseStatus omitting asOf & asOfInstant defaults to host-bound authEvalDate (2026-06-01).
	earlyClockCalls.Store(0)
	scopedEarlyStatus, err := scopedEarly.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:            "2026-05",
		ApplyClosePolicy: true,
	})
	if err != nil {
		t.Fatalf("scopedEarly.MonthlyCloseStatus: %v", err)
	}
	if earlyClockCalls.Load() != 1 {
		t.Fatalf("EvalInstant called %d times, want 1", earlyClockCalls.Load())
	}
	if scopedEarlyStatus.ResolvedAsOf != "2026-06-01" || scopedEarlyStatus.SLOStatus != MonthlyCloseSLOStatusNotYetEligible {
		t.Fatalf("scopedEarlyStatus = (%s, %s), want 2026-06-01 / not_yet_eligible", scopedEarlyStatus.ResolvedAsOf, scopedEarlyStatus.SLOStatus)
	}

	// Scoped caller attempting to spoof asOf: 2026-06-02 (> host authEvalDate 2026-06-01) fails closed.
	_, err = scopedEarly.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:            "2026-05",
		AsOf:             "2026-06-02",
		ApplyClosePolicy: true,
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonEvaluationDateExceedsHostClock)

	// Scoped CloseMonth at 2026-06-02T01:30:00Z blocks on earliestEligibleDate with ZERO writes.
	spy.reset()
	_, err = scopedEarly.CloseMonth(ctx, CloseMonthRequest{
		Month:      "2026-05",
		Idempotent: true,
		StandingAuth: &StandingAuthContext{
			GrantID:        "grant-f1",
			ActorID:        "agent:closer",
			IdempotencyKey: "f1-too-early",
		},
	})
	if err == nil || !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("early CloseMonth err = %v, want ErrInvalidInput", err)
	}
	if ptr, ok := InputPointer(err); !ok || ptr != "/asOf" {
		t.Fatalf("early CloseMonth pointer = (%q, %t), want /asOf", ptr, ok)
	}
	if writes := spy.snapshotWrites(); len(writes) != 0 {
		t.Fatalf("early CloseMonth wrote %d records, want 0", len(writes))
	}

	// Scoped CloseMonth attempting future asOfInstant (2026-06-02T04:00:00Z > host clock 2026-06-01) fails closed.
	spy.reset()
	_, err = scopedEarly.CloseMonth(ctx, CloseMonthRequest{
		Month:       "2026-05",
		AsOfInstant: "2026-06-02T04:00:00Z",
		StandingAuth: &StandingAuthContext{
			GrantID:        "grant-f1",
			ActorID:        "agent:closer",
			IdempotencyKey: "f1-future-spoof",
		},
	})
	assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonEvaluationDateExceedsHostClock)
	if writes := spy.snapshotWrites(); len(writes) != 0 {
		t.Fatalf("spoofed future CloseMonth wrote %d records, want 0", len(writes))
	}

	// 2. Host clock 2026-06-02T04:00:00Z -> America/New_York = 2026-06-02T00:00:00-04:00 -> 2026-06-02 (on_track -> met).
	var readyClockCalls atomic.Int32
	scopedReady, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
		ActorID: "agent:closer",
		EvalInstant: func() time.Time {
			readyClockCalls.Add(1)
			return time.Date(2026, 6, 2, 4, 0, 0, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatalf("WithStandingAuthorizationScope(ready): %v", err)
	}

	readyStatus, err := scopedReady.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:            "2026-05",
		ApplyClosePolicy: true,
	})
	if err != nil {
		t.Fatalf("scopedReady.MonthlyCloseStatus: %v", err)
	}
	if readyStatus.ResolvedAsOf != "2026-06-02" || readyStatus.Status != MonthlyCloseStatusReady || !readyStatus.CanClose || readyStatus.SLOStatus != MonthlyCloseSLOStatusOnTrack {
		t.Fatalf("readyStatus = (asOf=%s status=%s canClose=%t slo=%s blockers=%v)", readyStatus.ResolvedAsOf, readyStatus.Status, readyStatus.CanClose, readyStatus.SLOStatus, readyStatus.Blockers)
	}
	if len(readyStatus.Gates) != MonthlyCloseGateCountWithCompleteness || readyStatus.Gates[6].Code != MonthlyCloseGateFinancialCompleteness || !readyStatus.Gates[6].Blocking || readyStatus.Gates[6].Status != MonthlyCloseGateStatusPass {
		t.Fatalf("expected blocking Gate 7 pass, got gates=%+v", readyStatus.Gates)
	}
	nw, nwOK := readyStatus.BalanceSheet.NetWorth.Value()
	if !nwOK || nw.Cents() != 98765_44 {
		t.Fatalf("Case F1 netWorth = (%v, %t), want $98,765.44 (9876544 cents)", nw, nwOK)
	}

	// Verify stale expectedSnapshotDigest fails closed with ErrRevisionConflict and zero writes.
	spy.reset()
	_, err = scopedReady.CloseMonth(ctx, CloseMonthRequest{
		Month: "2026-05",
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f1",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: strings.Repeat("0", 64),
			IdempotencyKey:         "f1-stale-digest",
		},
	})
	assertStandingAuthError(t, err, ErrRevisionConflict, StandingAuthDecisionRequiresExplicitApproval, StandingAuthReasonSnapshotDigestMismatch)
	if writes := spy.snapshotWrites(); len(writes) != 0 {
		t.Fatalf("stale-digest CloseMonth wrote %d records, want 0", len(writes))
	}

	// Execute standing-authorized CloseMonth at 2026-06-02T04:00:00Z with exact pre-mutation digest.
	preState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	spy.reset()
	readyClockCalls.Store(0)
	closedEnv, err := scopedReady.CloseMonth(ctx, CloseMonthRequest{
		Month:      "2026-05",
		Idempotent: true,
		StandingAuth: &StandingAuthContext{
			GrantID:                "grant-f1",
			ActorID:                "agent:closer",
			ExpectedSnapshotDigest: preState.Digest,
			IdempotencyKey:         "f1-close-rev1",
		},
	})
	if err != nil {
		t.Fatalf("scopedReady.CloseMonth: %v", err)
	}
	if readyClockCalls.Load() != 1 {
		t.Fatalf("CloseMonth sampled EvalInstant %d times, want 1", readyClockCalls.Load())
	}
	if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) > 0 {
		t.Fatalf("standing-auth CloseMonth triggered prohibited writes: %v", v)
	}
	if closedEnv.Revision != "1" || closedEnv.Status != EnvelopeStatusActive || closedEnv.Payload.ClosedAsOf != "2026-06-02" {
		t.Fatalf("closedEnv = (rev=%s status=%s closedAsOf=%s), want rev=1 active 2026-06-02", closedEnv.Revision, closedEnv.Status, closedEnv.Payload.ClosedAsOf)
	}
	closedNW, closedNWOK := closedEnv.Payload.BalanceSheet.NetWorth.Value()
	if !closedNWOK || closedNW.Cents() != 98765_44 {
		t.Fatalf("closed netWorth = (%v, %t), want $98,765.44", closedNW, closedNWOK)
	}
	// Verify $0.00 usage receipt recorded in (grant-f1, monthly_close, 2026-06).
	if gotUsed := mustBucketSum(t, h, "grant-f1", StandingAuthClassMonthlyClose, "2026-06"); gotUsed != 0 {
		t.Fatalf("monthly_close cumulative used = %d, want 0", gotUsed)
	}

	// Post-close MonthlyCloseStatus emits sloStatus == "met" and changedSinceClose == false.
	afterCloseStatus, err := scopedReady.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:            "2026-05",
		ApplyClosePolicy: true,
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(after close): %v", err)
	}
	if afterCloseStatus.Status != MonthlyCloseStatusClosed || afterCloseStatus.SLOStatus != MonthlyCloseSLOStatusMet || afterCloseStatus.CloseSLO == nil || afterCloseStatus.CloseSLO.ClosedAsOf != "2026-06-02" || afterCloseStatus.ChangedSinceClose {
		t.Fatalf("afterCloseStatus = (status=%s slo=%s closeSlo=%+v changed=%t)", afterCloseStatus.Status, afterCloseStatus.SLOStatus, afterCloseStatus.CloseSLO, afterCloseStatus.ChangedSinceClose)
	}

	// Strict JSON round-trip check on MonthlyCloseStatusResult with CloseSLO & SLOStatus.
	rawStatus, err := json.Marshal(afterCloseStatus)
	if err != nil {
		t.Fatalf("marshal afterCloseStatus: %v", err)
	}
	var decodedStatus MonthlyCloseStatusResult
	if err := json.Unmarshal(rawStatus, &decodedStatus); err != nil {
		t.Fatalf("unmarshal afterCloseStatus: %v", err)
	}
	if decodedStatus.SLOStatus != MonthlyCloseSLOStatusMet || decodedStatus.CloseSLO == nil || decodedStatus.CloseSLO.ReportingTimezone != "America/New_York" {
		t.Fatalf("round-tripped afterCloseStatus = %+v", decodedStatus)
	}

	// 3. Idempotent re-run on unchanged closed month returns Rev 1 with ZERO writes.
	spy.reset()
	idemEnv, err := scopedReady.CloseMonth(ctx, CloseMonthRequest{
		Month:      "2026-05",
		Idempotent: true,
		StandingAuth: &StandingAuthContext{
			GrantID:        "grant-f1",
			ActorID:        "agent:closer",
			IdempotencyKey: "f1-close-rerun",
		},
	})
	if err != nil {
		t.Fatalf("idempotent re-run CloseMonth: %v", err)
	}
	if idemEnv.Revision != "1" || idemEnv.Payload.SnapshotDigest != closedEnv.Payload.SnapshotDigest {
		t.Fatalf("idempotent re-run returned different record: got=%+v want rev=1 digest=%s", idemEnv, closedEnv.Payload.SnapshotDigest)
	}
	if writes := spy.snapshotWrites(); len(writes) != 0 {
		t.Fatalf("idempotent re-run wrote %d records, want 0: %+v", len(writes), writes)
	}

	// Non-idempotent re-run returns ErrAlreadyExists with ZERO writes.
	spy.reset()
	_, err = scopedReady.CloseMonth(ctx, CloseMonthRequest{
		Month:      "2026-05",
		Idempotent: false,
		StandingAuth: &StandingAuthContext{
			GrantID:        "grant-f1",
			ActorID:        "agent:closer",
			IdempotencyKey: "f1-close-non-idem",
		},
	})
	if !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("non-idempotent re-run err = %v, want ErrAlreadyExists", err)
	}
	if writes := spy.snapshotWrites(); len(writes) != 0 {
		t.Fatalf("non-idempotent re-run wrote %d records, want 0", len(writes))
	}

	// 4. Post-close drift causes idempotent: true to fail closed with ErrAlreadyExists and ZERO writes.
	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2026-06-03",
		Payload: HouseholdEntity{
			ID:          "entity-drift-test",
			Kind:        HouseholdEntityPerson,
			DisplayName: "Drift Trigger",
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(drift): %v", err)
	}
	spy.reset()
	_, err = scopedReady.CloseMonth(ctx, CloseMonthRequest{
		Month:      "2026-05",
		Idempotent: true,
		StandingAuth: &StandingAuthContext{
			GrantID:        "grant-f1",
			ActorID:        "agent:closer",
			IdempotencyKey: "f1-close-drifted",
		},
	})
	if !errors.Is(err, ErrAlreadyExists) || !strings.Contains(err.Error(), "restate-month") {
		t.Fatalf("drifted idempotent CloseMonth err = %v, want ErrAlreadyExists directing to restate-month", err)
	}
	if writes := spy.snapshotWrites(); len(writes) != 0 {
		t.Fatalf("drifted idempotent CloseMonth wrote %d records, want 0", len(writes))
	}
}

func TestAutonomousCloseMonthAllSixSLOStates(t *testing.T) {
	ctx := t.Context()
	h, _ := seedAutonomousCloseCaseF1Household(t, true, true, true)

	// Unclosed 2026-05 across all 4 unclosed SLO states:
	//   earliestEligibleDay=2 (2026-06-02), targetCloseDay=5 (2026-06-05), escalationDay=10 (2026-06-10)
	unclosedCases := []struct {
		asOf    string
		wantSLO string
		elig    bool
	}{
		{"2026-06-01", MonthlyCloseSLOStatusNotYetEligible, false},
		{"2026-06-02", MonthlyCloseSLOStatusOnTrack, true},
		{"2026-06-05", MonthlyCloseSLOStatusOnTrack, true},
		{"2026-06-06", MonthlyCloseSLOStatusPastTarget, true},
		{"2026-06-10", MonthlyCloseSLOStatusPastTarget, true},
		{"2026-06-11", MonthlyCloseSLOStatusEscalated, true},
	}
	for _, tc := range unclosedCases {
		res, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:            "2026-05",
			AsOf:             tc.asOf,
			ApplyClosePolicy: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(%s): %v", tc.asOf, err)
		}
		if res.SLOStatus != tc.wantSLO || res.CloseSLO == nil || res.CloseSLO.EligibleToClose != tc.elig {
			t.Fatalf("asOf=%s: got slo=%q elig=%v, want %q elig=%v", tc.asOf, res.SLOStatus, res.CloseSLO.EligibleToClose, tc.wantSLO, tc.elig)
		}
	}

	// Close on 2026-06-06 (after targetCloseDate 2026-06-05) -> met_late.
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month:            "2026-05",
		AsOf:             "2026-06-06",
		ApplyClosePolicy: true,
	}); err != nil {
		t.Fatalf("CloseMonth(late): %v", err)
	}
	lateStatus, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
		Month:            "2026-05",
		AsOf:             "2026-06-12",
		ApplyClosePolicy: true,
	})
	if err != nil {
		t.Fatalf("MonthlyCloseStatus(met_late): %v", err)
	}
	if lateStatus.SLOStatus != MonthlyCloseSLOStatusMetLate || lateStatus.CloseSLO == nil || lateStatus.CloseSLO.ClosedAsOf != "2026-06-06" {
		t.Fatalf("met_late status = %q summary=%+v, want met_late closedAsOf=2026-06-06", lateStatus.SLOStatus, lateStatus.CloseSLO)
	}
}

func TestAutonomousCloseMonthCaseF2NonBlockingOverrunsVsBlockingEvidence(t *testing.T) {
	ctx := t.Context()

	t.Run("budget overruns, sweep recommendations, and mandate warnings never block CloseMonth", func(t *testing.T) {
		h, spy := seedAutonomousCloseCaseF1Household(t, true, true, false)

		// Add dining spending target ($600.00) and dining spending ($950.00 overrun!) on checking,
		// then reconcile checking through 2026-05-31 at $11,395.67 ($12,345.67 - $950.00).
		diningTarget := USDFromCents(600_00)
		if _, err := h.SaveCategorySpendingTarget(ctx, SaveCategorySpendingTargetRequest{
			Month:    "2026-05",
			Category: "dining",
			Target:   &diningTarget,
		}); err != nil {
			t.Fatalf("SaveCategorySpendingTarget: %v", err)
		}
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "CHK-DINING-OVER",
			Date:        "2026-05-22",
			Name:        "Bistro Overrun",
			Cents:       -950_00,
			Allocations: []budget.PostingAllocation{{Category: "dining", Cents: -950_00}},
		})
		overrunClose := USDFromCents(11395_67)
		if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
			Destination: "checking",
			Date:        "2026-05-31",
			Opening:     &DatedCash{Date: "2026-05-01", Amount: USDFromCents(0)},
			BankClose:   &overrunClose,
		}); err != nil {
			t.Fatalf("FinishBankReconciliation(checking overrun): %v", err)
		}

		// Configure a HouseholdMandate whose cashReserveFloor ($50,000.00) exceeds checking cash
		// so Gate 6 (mandate_compliance) emits warn/breach AND Gate 5 (sweep_review) runs.
		if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			EffectiveAt: "2026-05-01",
			Payload: HouseholdMandate{
				CashReserveFloor:    USDFromCents(50000_00),
				CashReserveTarget:   USDFromCents(60000_00),
				MonthlyInvestTarget: USDFromCents(1500_00),
				AllocationTargets: []MandateAllocationTarget{
					{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
					{AssetClass: "bonds", TargetBps: 4000, BandBps: 500},
				},
				MaxSingleStockBps:           2000,
				MinUmbrellaCoverageRatioBps: 10000,
				TaxPriorityOrder:            []string{"emergency_cash", "taxable_brokerage"},
				AlertMaterialityUSD:         USDFromCents(500_00),
				FamilyPriorities:            []string{"Maintain reserve"},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate: %v", err)
		}

		scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
			ActorID:     "agent:closer",
			EvalInstant: func() time.Time { return time.Date(2026, 6, 4, 15, 0, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("WithStandingAuthorizationScope: %v", err)
		}

		// Verify sweep_review and mandate_compliance are non-blocking and status is ready.
		reserveFloor := USDFromCents(1000_00)
		st, err := scoped.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:             "2026-05",
			ApplyClosePolicy:  true,
			SweepReserveFloor: &reserveFloor,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(Case F2 overruns): %v", err)
		}
		if st.Status != MonthlyCloseStatusReady || !st.CanClose {
			t.Fatalf("Case F2 expected ready despite overruns/mandate warning, got status=%q blockers=%v gates=%+v", st.Status, st.Blockers, st.Gates)
		}
		if st.Gates[4].Code != MonthlyCloseGateSweepReview || st.Gates[4].Blocking {
			t.Fatalf("Gate 5 must be non-blocking sweep_review, got %+v", st.Gates[4])
		}
		if st.Gates[5].Code != MonthlyCloseGateMandateCompliance || st.Gates[5].Blocking || st.Gates[5].Status != MonthlyCloseGateStatusWarn {
			t.Fatalf("Gate 6 must be non-blocking mandate_compliance warn, got %+v", st.Gates[5])
		}

		// Standing-authorized CloseMonth closes cleanly despite dining overrun, sweep recommendation, and mandate warn!
		spy.reset()
		closedEnv, err := scoped.CloseMonth(ctx, CloseMonthRequest{
			Month:             "2026-05",
			Idempotent:        true,
			SweepReserveFloor: &reserveFloor,
			StandingAuth: &StandingAuthContext{
				GrantID:        "grant-f1",
				ActorID:        "agent:closer",
				IdempotencyKey: "f2-close-with-overruns",
			},
		})
		if err != nil {
			t.Fatalf("Case F2 CloseMonth unexpectedly blocked on non-blocking overruns/warnings: %v", err)
		}
		if closedEnv.Revision != "1" || closedEnv.Payload.ClosedAsOf != "2026-06-04" {
			t.Fatalf("unexpected closedEnv: rev=%s closedAsOf=%s", closedEnv.Revision, closedEnv.Payload.ClosedAsOf)
		}
	})

	t.Run("missing bank reconciliation blocks CloseMonth and escalates past escalationDay", func(t *testing.T) {
		h, spy := seedAutonomousCloseCaseF1Household(t, true, true, false)

		// On 2026-06-04: blocked (Gate 2 fail), sloStatus == on_track.
		stOnTrack, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:            "2026-05",
			AsOf:             "2026-06-04",
			ApplyClosePolicy: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(2026-06-04): %v", err)
		}
		if stOnTrack.Status != MonthlyCloseStatusNeedsReconciliation || stOnTrack.CanClose || stOnTrack.SLOStatus != MonthlyCloseSLOStatusOnTrack {
			t.Fatalf("2026-06-04 status = (%s, canClose=%t, slo=%s), want needs_reconciliation/false/on_track", stOnTrack.Status, stOnTrack.CanClose, stOnTrack.SLOStatus)
		}

		// On 2026-06-11: blocked (Gate 2 fail), sloStatus == escalated.
		stEscalated, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:            "2026-05",
			AsOf:             "2026-06-11",
			ApplyClosePolicy: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(2026-06-11): %v", err)
		}
		if stEscalated.Status != MonthlyCloseStatusNeedsReconciliation || stEscalated.SLOStatus != MonthlyCloseSLOStatusEscalated {
			t.Fatalf("2026-06-11 status = (%s, slo=%s), want needs_reconciliation/escalated", stEscalated.Status, stEscalated.SLOStatus)
		}

		// Standing-authorized CloseMonth fails closed with zero writes.
		scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
			ActorID:     "agent:closer",
			EvalInstant: func() time.Time { return time.Date(2026, 6, 11, 15, 0, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("WithStandingAuthorizationScope: %v", err)
		}
		spy.reset()
		if _, err := scoped.CloseMonth(ctx, CloseMonthRequest{
			Month: "2026-05",
			StandingAuth: &StandingAuthContext{
				GrantID:        "grant-f1",
				ActorID:        "agent:closer",
				IdempotencyKey: "f2-missing-bank-rec",
			},
		}); err == nil || !strings.Contains(err.Error(), MonthlyCloseGateBankReconciliation) {
			t.Fatalf("CloseMonth without bank reconciliation = %v, want bank_reconciliation block", err)
		}
		if writes := spy.snapshotWrites(); len(writes) != 0 {
			t.Fatalf("blocked CloseMonth wrote %d records, want 0", len(writes))
		}
	})

	t.Run("missing A1/A2 sync coverage blocks CloseMonth via Gate 7 and escalates past escalationDay", func(t *testing.T) {
		h, spy := seedAutonomousCloseCaseF1Household(t, true, false, true)

		st04, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:            "2026-05",
			AsOf:             "2026-06-04",
			ApplyClosePolicy: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(2026-06-04): %v", err)
		}
		if st04.Status != MonthlyCloseStatusNeedsReconciliation || st04.SLOStatus != MonthlyCloseSLOStatusOnTrack || len(st04.Blockers) != 1 || st04.Blockers[0] != MonthlyCloseGateFinancialCompleteness {
			t.Fatalf("2026-06-04 missing coverage = (status=%s slo=%s blockers=%v)", st04.Status, st04.SLOStatus, st04.Blockers)
		}

		st11, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month:            "2026-05",
			AsOf:             "2026-06-11",
			ApplyClosePolicy: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(2026-06-11): %v", err)
		}
		if st11.Status != MonthlyCloseStatusNeedsReconciliation || st11.SLOStatus != MonthlyCloseSLOStatusEscalated {
			t.Fatalf("2026-06-11 missing coverage = (status=%s slo=%s)", st11.Status, st11.SLOStatus)
		}

		scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
			ActorID:     "agent:closer",
			EvalInstant: func() time.Time { return time.Date(2026, 6, 11, 15, 0, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("WithStandingAuthorizationScope: %v", err)
		}
		spy.reset()
		if _, err := scoped.CloseMonth(ctx, CloseMonthRequest{
			Month: "2026-05",
			StandingAuth: &StandingAuthContext{
				GrantID:        "grant-f1",
				ActorID:        "agent:closer",
				IdempotencyKey: "f2-missing-cov",
			},
		}); err == nil || !strings.Contains(err.Error(), MonthlyCloseGateFinancialCompleteness) {
			t.Fatalf("CloseMonth without sync coverage = %v, want financial_completeness block", err)
		}
		if writes := spy.snapshotWrites(); len(writes) != 0 {
			t.Fatalf("blocked CloseMonth wrote %d records, want 0", len(writes))
		}

		// Scoped agent cannot bypass Gate 7 by injecting completenessExcludedDomains not in ClosePolicy.
		spy.reset()
		if _, err := scoped.CloseMonth(ctx, CloseMonthRequest{
			Month:                       "2026-05",
			CompletenessExcludedDomains: []string{"checking_savings", "credit_cards", "brokerage"},
			StandingAuth: &StandingAuthContext{
				GrantID:        "grant-f1",
				ActorID:        "agent:closer",
				IdempotencyKey: "f2-bypass-exclusions",
			},
		}); err == nil || !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("bypassing ClosePolicy exclusions = %v, want ErrInvalidInput", err)
		}
		if writes := spy.snapshotWrites(); len(writes) != 0 {
			t.Fatalf("rejected exclusion bypass wrote %d records, want 0", len(writes))
		}
	})
}

func TestAutonomousCloseMonthBackwardCompatibilityAndSecurityInvariants(t *testing.T) {
	ctx := t.Context()

	t.Run("raw C7 callers omitting applyClosePolicy/idempotent/standingAuth preserve 100% backward compatibility", func(t *testing.T) {
		// Seed household with an active ClosePolicy (earliestEligibleDay=15, requireFinancialCompleteness=true)
		// and MISSING sync coverage. A raw C7 caller omitting applyClosePolicy/standingAuth must still
		// see the 6-gate legacy checklist and close cleanly on 2026-06-01 (before day 15).
		h, _ := seedAutonomousCloseCaseF1Household(t, false, false, true)
		if _, err := h.SaveClosePolicy(ctx, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC), SaveClosePolicyRequest{
			EffectiveAt: "2026-05-01",
			Payload: ClosePolicy{
				ReportingTimezone:            "America/New_York",
				EarliestEligibleDay:          15,
				TargetCloseDay:               20,
				EscalationDay:                25,
				RequireFinancialCompleteness: true,
				AllowAuthorizedExceptions:    false,
				QuoteMaxAgeDays:              7,
			},
		}); err != nil {
			t.Fatalf("SaveClosePolicy: %v", err)
		}

		rawStatus, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month: "2026-05",
			AsOf:  "2026-06-01",
		})
		if err != nil {
			t.Fatalf("raw MonthlyCloseStatus: %v", err)
		}
		if rawStatus.Status != MonthlyCloseStatusReady || !rawStatus.CanClose || len(rawStatus.Gates) != MonthlyCloseGateCount || rawStatus.CompletenessSummary != nil {
			t.Fatalf("raw C7 status regressed: status=%s canClose=%t gates=%d comp=%+v", rawStatus.Status, rawStatus.CanClose, len(rawStatus.Gates), rawStatus.CompletenessSummary)
		}
		// Diagnostic SLO is still visible when a policy exists.
		if rawStatus.SLOStatus != MonthlyCloseSLOStatusNotYetEligible {
			t.Fatalf("expected informational sloStatus=not_yet_eligible, got %q", rawStatus.SLOStatus)
		}

		// Raw C7 CloseMonth succeeds on 2026-06-01 without applyClosePolicy.
		rawClosed, err := h.CloseMonth(ctx, CloseMonthRequest{
			Month: "2026-05",
			AsOf:  "2026-06-01",
		})
		if err != nil {
			t.Fatalf("raw C7 CloseMonth: %v", err)
		}
		if rawClosed.Revision != "1" || len(rawClosed.Payload.Gates) != MonthlyCloseGateCount {
			t.Fatalf("raw C7 CloseMonth unexpected envelope: rev=%s gates=%d", rawClosed.Revision, len(rawClosed.Payload.Gates))
		}
	})

	t.Run("unscoped standingAuth, scoped missing standingAuth, and scoped ClosePolicy writes fail closed", func(t *testing.T) {
		h, spy := seedAutonomousCloseCaseF1Household(t, true, true, true)

		// Unscoped CloseMonth with standingAuth -> standing_auth_scope_required.
		spy.reset()
		_, err := h.CloseMonth(ctx, CloseMonthRequest{
			Month: "2026-05",
			AsOf:  "2026-06-02",
			StandingAuth: &StandingAuthContext{
				GrantID:        "grant-f1",
				ActorID:        "agent:closer",
				IdempotencyKey: "unscoped-close",
			},
		})
		assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonScopeRequired)
		if len(spy.snapshotWrites()) != 0 {
			t.Fatal("unscoped standingAuth CloseMonth wrote records")
		}

		scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
			ActorID:     "agent:closer",
			EvalInstant: func() time.Time { return time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("WithStandingAuthorizationScope: %v", err)
		}

		// Scoped CloseMonth omitting standingAuth -> standing_auth_scope_required.
		spy.reset()
		_, err = scoped.CloseMonth(ctx, CloseMonthRequest{
			Month: "2026-05",
			AsOf:  "2026-06-02",
		})
		assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonScopeRequired)
		if len(spy.snapshotWrites()) != 0 {
			t.Fatal("scoped missing-standingAuth CloseMonth wrote records")
		}

		// Scoped SaveClosePolicy and ArchiveClosePolicy fail closed with prohibited_self_escalation.
		spy.reset()
		_, err = scoped.SaveClosePolicy(ctx, time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC), SaveClosePolicyRequest{
			EffectiveAt:      "2026-06-02",
			ExpectedRevision: "1",
			Payload: ClosePolicy{
				ReportingTimezone:   "UTC",
				EarliestEligibleDay: 1,
				TargetCloseDay:      2,
				EscalationDay:       3,
			},
		})
		assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonProhibitedSelfEscalation)
		_, err = scoped.ArchiveClosePolicy(ctx, time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC), ArchiveClosePolicyRequest{
			EffectiveAt:      "2026-06-02",
			ExpectedRevision: "1",
		})
		assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonProhibitedSelfEscalation)
		if len(spy.snapshotWrites()) != 0 {
			t.Fatal("scoped ClosePolicy mutations wrote records")
		}

		// Unscoped MonthlyCloseStatus omitting both asOf and asOfInstant fails closed at /asOf.
		_, err = h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-05"})
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("unscoped omitted asOf/asOfInstant err = %v, want ErrInvalidInput", err)
		}
		if ptr, ok := InputPointer(err); !ok || ptr != "/asOf" {
			t.Fatalf("omitted asOf pointer = (%q, %t), want /asOf", ptr, ok)
		}

		// Mutually exclusive asOf and asOfInstant rejected at /asOfInstant.
		var badReq MonthlyCloseStatusRequest
		err = json.Unmarshal([]byte(`{"month":"2026-05","asOf":"2026-06-02","asOfInstant":"2026-06-02T04:00:00Z"}`), &badReq)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("both asOf and asOfInstant err = %v, want ErrInvalidInput", err)
		}
		if ptr, ok := InputPointer(err); !ok || ptr != "/asOfInstant" {
			t.Fatalf("both asOf and asOfInstant pointer = (%q, %t), want /asOfInstant", ptr, ok)
		}

		// Unscoped CloseMonth with idempotent: true on an already-closed unchanged month returns Rev 1 with zero writes.
		first, err := h.CloseMonth(ctx, CloseMonthRequest{
			Month:            "2026-05",
			AsOf:             "2026-06-02",
			ApplyClosePolicy: true,
			Idempotent:       true,
		})
		if err != nil {
			t.Fatalf("unscoped first idempotent CloseMonth: %v", err)
		}
		spy.reset()
		second, err := h.CloseMonth(ctx, CloseMonthRequest{
			Month:            "2026-05",
			AsOf:             "2026-06-03",
			ApplyClosePolicy: true,
			Idempotent:       true,
		})
		if err != nil || second.Revision != first.Revision || second.Payload.SnapshotDigest != first.Payload.SnapshotDigest {
			t.Fatalf("unscoped second idempotent CloseMonth = (%+v, %v)", second, err)
		}
		if len(spy.snapshotWrites()) != 0 {
			t.Fatalf("unscoped idempotent re-run wrote %d records, want 0", len(spy.snapshotWrites()))
		}

		// Revoked grant fails closed EVEN on an idempotent: true re-run of an already-closed month!
		if _, err := h.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
			ID:               "grant-f1",
			ExpectedRevision: "1",
			RevokedAt:        "2026-06-02T10:00:00Z",
			RevokedBy:        "entity-alex",
			RevocationReason: "revoke test",
			EffectiveAt:      "2026-06-02",
		}); err != nil {
			t.Fatalf("RevokeStandingAuthorization: %v", err)
		}
		_, err = scoped.CloseMonth(ctx, CloseMonthRequest{
			Month:      "2026-05",
			Idempotent: true,
			StandingAuth: &StandingAuthContext{
				GrantID:        "grant-f1",
				ActorID:        "agent:closer",
				IdempotencyKey: "after-revoke",
			},
		})
		assertStandingAuthError(t, err, ErrWriteNotPermitted, StandingAuthDecisionDenied, StandingAuthReasonGrantRevoked)
	})
}

func TestAutonomousCloseMonthContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h, _ := seedAutonomousCloseCaseF1Household(t, true, true, true)
	if _, err := h.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{Month: "2026-05", AsOf: "2026-06-02"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled MonthlyCloseStatus = %v, want context.Canceled", err)
	}
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{Month: "2026-05", AsOf: "2026-06-02"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled CloseMonth = %v, want context.Canceled", err)
	}
}
