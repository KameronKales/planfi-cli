package planning

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

type recordedWrite struct {
	Op    string // "put" or "delete"
	Key   household.Key
	Value []byte
}

type recordingSpyStore struct {
	inner  household.Store
	mu     sync.Mutex
	writes []recordedWrite
}

func newRecordingSpyStore(inner household.Store) *recordingSpyStore {
	return &recordingSpyStore{inner: inner}
}

func (s *recordingSpyStore) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes = nil
}

func (s *recordingSpyStore) snapshotWrites() []recordedWrite {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedWrite, len(s.writes))
	copy(out, s.writes)
	return out
}

func (s *recordingSpyStore) View(ctx context.Context, fn func(household.Reader) error) error {
	return s.inner.View(ctx, fn)
}

func (s *recordingSpyStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	var txWrites []recordedWrite
	err := s.inner.Update(ctx, func(w household.Writer) error {
		spy := &recordingSpyWriter{inner: w, log: &txWrites}
		return fn(spy)
	})
	if err == nil {
		s.mu.Lock()
		s.writes = append(s.writes, txWrites...)
		s.mu.Unlock()
	}
	return err
}

func (s *recordingSpyStore) Close() error { return s.inner.Close() }

type recordingSpyWriter struct {
	inner household.Writer
	log   *[]recordedWrite
}

func (w *recordingSpyWriter) Get(k household.Key) ([]byte, error) { return w.inner.Get(k) }

func (w *recordingSpyWriter) Scan(collection string, opts household.ScanOptions) ([]household.Record, error) {
	return w.inner.Scan(collection, opts)
}

func (w *recordingSpyWriter) Put(k household.Key, value []byte) error {
	valCopy := make([]byte, len(value))
	copy(valCopy, value)
	keyCopy := household.Key{Collection: k.Collection, Parts: slices.Clone(k.Parts)}
	*w.log = append(*w.log, recordedWrite{Op: "put", Key: keyCopy, Value: valCopy})
	return w.inner.Put(k, value)
}

func (w *recordingSpyWriter) Delete(k household.Key) error {
	keyCopy := household.Key{Collection: k.Collection, Parts: slices.Clone(k.Parts)}
	*w.log = append(*w.log, recordedWrite{Op: "delete", Key: keyCopy})
	return w.inner.Delete(k)
}

func detectProhibitedStandingAuthWrites(writes []recordedWrite) []string {
	var violations []string
	for _, w := range writes {
		if IsStandingAuthProhibitedKey(w.Key) {
			violations = append(violations, "prohibited_collection_write:"+w.Key.Collection+":"+strings.Join(w.Key.Parts, "/"))
			continue
		}
		if w.Op == "put" && (w.Key.Collection == exceptionStateCurrentCollection || w.Key.Collection == exceptionStateRevisionCollection) {
			var stored storage.RevisionRecord
			if err := json.Unmarshal(w.Value, &stored); err != nil {
				violations = append(violations, "malformed_exception_state_write:"+w.Key.Collection)
				continue
			}
			env, err := DecodeVersioned[ExceptionState]([]byte(stored.Envelope), ExceptionStateSchemaVersion, nil)
			if err != nil {
				violations = append(violations, "invalid_exception_state_envelope:"+w.Key.Collection)
				continue
			}
			if env.Payload.Status == ExceptionStatusAcknowledged || env.Payload.Status == ExceptionStatusSnoozed {
				violations = append(violations, "prohibited_exception_authorization_write:"+string(env.Payload.Status)+":"+env.Payload.Fingerprint)
			}
		}
	}
	return violations
}

func TestStandingAuthAllowlistCollectionAndGateInvariance(t *testing.T) {
	ctx := t.Context()

	t.Run("negative controls prove writer spy catches prohibited collections and acknowledged/snoozed exceptions", func(t *testing.T) {
		spy := newRecordingSpyStore(memory.New())
		h := &Household{db: spy}
		seedStandingAuthEntities(t, h)

		// 1. Writing to v1/datasource* is caught by spy
		spy.reset()
		if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
			EffectiveAt: "2026-05-01",
			Payload: DataSource{
				ID:               "src-checking",
				Name:             "Checking Feed",
				Kind:             DataSourceKindAggregator,
				SupportedDomains: []DataSourceDomain{DataSourceDomainTransactions},
				ValuationPolicy:  ValuationPolicyObserved,
				Bindings: []AccountSourceBinding{{
					TargetRef:         "bank:checking",
					BankAccountKind:   "deposit",
					ExternalAccountID: "ext-chk",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainTransactions},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainTransactions: 10},
				}},
			},
		}); err != nil {
			t.Fatalf("SaveDataSource: %v", err)
		}
		if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) == 0 {
			t.Fatal("expected spy to detect prohibited v1/datasource write")
		}

		// 2. Writing to v1/synccoverage* is caught by spy
		spy.reset()
		if _, err := h.RecordSyncCoverage(ctx, RecordSyncCoverageRequest{
			SourceID:       "src-checking",
			Domain:         DataSourceDomainTransactions,
			TargetRef:      "bank:checking",
			Status:         SyncCoverageStatusComplete,
			CoveredFrom:    "2026-05-01",
			CoveredThrough: "2026-05-31",
			LastSyncedAt:   "2026-05-31T23:00:00Z",
			EffectiveAt:    "2026-05-31",
		}); err != nil {
			t.Fatalf("RecordSyncCoverage: %v", err)
		}
		if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) == 0 {
			t.Fatal("expected spy to detect prohibited v1/synccoverage write")
		}

		// 3. Writing to v1/documentref* is caught by spy
		spy.reset()
		if _, err := h.SaveDocumentRef(ctx, SaveDocumentRefRequest{
			EffectiveAt: "2026-05-31",
			Payload: DocumentRef{
				ID:            "doc-spy-neg",
				Kind:          "statement",
				Title:         "Statement",
				URI:           "file:///demo/s.pdf",
				SHA256:        strings.Repeat("a", 64),
				EffectiveDate: "2026-05-31",
				LinkedRefs:    []AssetRef{"entity:entity-alex"},
			},
		}); err != nil {
			t.Fatalf("SaveDocumentRef: %v", err)
		}
		if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) == 0 {
			t.Fatal("expected spy to detect prohibited v1/documentref write")
		}

		// 4. Writing acknowledged or snoozed ExceptionState is caught by spy
		for _, tc := range []struct {
			fp     string
			status ExceptionStatus
			snooze string
		}{
			{"exc-ack-1", ExceptionStatusAcknowledged, ""},
			{"exc-snooze-1", ExceptionStatusSnoozed, "2026-07-01"},
		} {
			spy.reset()
			if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
				EffectiveAt: "2026-06-05",
				Payload: ExceptionState{
					Fingerprint:  tc.fp,
					Status:       tc.status,
					SnoozedUntil: tc.snooze,
					Note:         "negative control",
					UpdatedBy:    "entity-alex",
				},
			}); err != nil {
				t.Fatalf("SaveExceptionState(%s): %v", tc.status, err)
			}
			v := detectProhibitedStandingAuthWrites(spy.snapshotWrites())
			if len(v) == 0 {
				t.Fatalf("expected spy to detect prohibited %s exception write", tc.status)
			}
		}

		// 5. Writing to v1/standingauthorization* is caught by spy
		spy.reset()
		g := sampleStandingAuthPayload("auth-neg")
		g.SnapshotDigest = ""
		if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
			EffectiveAt: "2026-05-01",
			Payload:     g,
		}); err != nil {
			t.Fatalf("SaveStandingAuthorization: %v", err)
		}
		if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) == 0 {
			t.Fatal("expected spy to detect prohibited v1/standingauthorization write")
		}
	})

	t.Run("failing close gates fixture proves non-vacuous Gate 7 openExceptions and prohibited-collection invariance", func(t *testing.T) {
		spy := newRecordingSpyStore(memory.New())
		h := &Household{db: spy}
		seedStandingAuthEntities(t, h)
		if _, err := h.SetOpeningCash(ctx, "2026-04-01", USDFromCents(10000_00), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		bmApr, err := h.ReconcileMonth(ctx, "2026-04", USDFromCents(10000_00), "")
		if err != nil {
			t.Fatalf("ReconcileMonth 2026-04: %v", err)
		}
		if _, err := h.CloseMonth(ctx, CloseMonthRequest{Month: "2026-04", AsOf: "2026-05-02"}); err != nil {
			t.Fatalf("CloseMonth 2026-04: %v", err)
		}
		// Introduce a -$20.00 late adjustment on closed 2026-04 so restate-month
		// executes an actual Rev 2 restatement through the recording writer spy
		// while 2026-05 remains actively failing Gate 7 close gates.
		if _, err := h.ReconcileMonth(ctx, "2026-04", USDFromCents(9980_00), bmApr.Reconciliation.Revision); err != nil {
			t.Fatalf("ReconcileMonth 2026-04 drift: %v", err)
		}

		// Seed failing-gate household for 2026-05:
		// (a) Active bank data source binding for bank:checking with NO sync coverage -> missing_sync_coverage!
		if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
			EffectiveAt: "2026-05-01",
			Payload: DataSource{
				ID:               "src-checking-main",
				Name:             "Main Checking",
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

		// (b) Uncategorized bank posting matching TWO enabled merchant rules -> CloseBlocking merchant_rule_conflict!
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "CHK-CONFLICT-1",
			Date:        "2026-05-15",
			Name:        "Corner Cafe Downtown",
			Cents:       -4250,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "checking",
			FITID:       "CHK-XFER-OUT",
			Date:        "2026-05-20",
			Name:        "Transfer to Savings",
			Cents:       -50000,
		})
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "savings",
			FITID:       "SAV-XFER-IN",
			Date:        "2026-05-20",
			Name:        "Transfer from Checking",
			Cents:       50000,
		})
		if _, err := h.SaveMerchantRule(ctx, MerchantRule{
			ID:            "rule-cafe-dining",
			Destination:   "checking",
			PayeeContains: "Corner Cafe",
			Category:      "dining",
		}); err != nil {
			t.Fatalf("SaveMerchantRule A: %v", err)
		}
		if _, err := h.SaveMerchantRule(ctx, MerchantRule{
			ID:            "rule-cafe-coffee",
			Destination:   "checking",
			PayeeContains: "Corner Cafe",
			Category:      "coffee",
		}); err != nil {
			t.Fatalf("SaveMerchantRule B: %v", err)
		}

		// (c) Active open blocking ExceptionState
		if _, err := h.SaveExceptionState(ctx, SaveExceptionStateRequest{
			EffectiveAt: "2026-05-31",
			Payload: ExceptionState{
				Fingerprint: "close:2026-05:missing-coverage",
				Status:      ExceptionStatusOpen,
				Note:        "Missing May checking sync coverage",
				UpdatedBy:   "entity-alex",
			},
		}); err != nil {
			t.Fatalf("SaveExceptionState open: %v", err)
		}

		// Helper to snapshot Gate 7 completeness, openExceptions count, and balance sheet.
		snapshotState := func() (FinancialCompletenessReport, int, MonthlyCloseBalanceSheet) {
			t.Helper()
			comp, err := h.AssessFinancialCompleteness(ctx, FinancialCompletenessRequest{
				Period: DateRange{From: "2026-05-01", Through: "2026-05-31"},
				AsOf:   "2026-06-05",
			})
			if err != nil {
				t.Fatalf("AssessFinancialCompleteness: %v", err)
			}
			excs, err := h.ListExceptionStates(ctx, ListExceptionStatesRequest{
				Status: ExceptionStatusOpen,
			})
			if err != nil {
				t.Fatalf("ListExceptionStates: %v", err)
			}
			var bs MonthlyCloseBalanceSheet
			if err := h.db.View(ctx, func(tx household.Reader) error {
				var bsErr error
				bs, bsErr = householdBalanceSheetAsOfTx(ctx, tx, "2026-05-31", nil)
				return bsErr
			}); err != nil {
				t.Fatalf("householdBalanceSheetAsOfTx: %v", err)
			}
			return comp, len(excs), bs
		}

		hasFindingCode := func(comp FinancialCompletenessReport, code string) bool {
			for _, f := range comp.Findings {
				if f.Category == code || strings.Contains(f.Fingerprint, code) {
					return true
				}
			}
			return false
		}

		// Seed standing-auth grant + active brokerage account + prior VTI quote so
		// EVERY hooked allow_class op executes through the recording writer spy
		// under real host-scoped standing authorization on this failing-gate fixture.
		if _, err := h.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
			EffectiveAt: "2026-04-01",
			Payload: StandingAuthorization{
				ID:               "grant-spy-all",
				Title:            "Spy Fixture All Allowlisted Classes",
				AuthorizedActors: []string{"agent:bookkeeper"},
				Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
					StandingAuthClassStatementIngestion:          {Single: saUSDPtr(15000_00), Cumulative: saUSDPtr(50000_00)},
					StandingAuthClassQuoteUpdate:                 {Single: saUSDPtr(5000_00), Cumulative: saUSDPtr(10000_00)},
					StandingAuthClassTransferPairing:             {Single: saUSDPtr(250_00), Cumulative: saUSDPtr(500_00)},
					StandingAuthClassImmaterialRestatement:       {Single: saUSDPtr(50_00), Cumulative: saUSDPtr(75_00)},
					StandingAuthClassMonthlyClose:                {},
					StandingAuthClassMerchantRuleApplication:     {},
					StandingAuthClassReconciliationExceptionSync: {},
					StandingAuthClassRoutineProposalCommit:       {},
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
		brokAcct, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "spy-broker",
				Name:        "Spy Brokerage",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-05-01",
				Balance:     KnownBalance(USDFromCents(10000_00)),
				Holdings: []InvestmentHolding{{
					Name:       "Cash",
					Value:      USDFromCents(10000_00),
					AssetClass: RebalancingHoldingsAssetClassKindCash,
				}},
			},
		})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}
		// Seed a separate unambiguous destination for apply-merchant-rules success check.
		seedCrossAccountBankPosting(t, ctx, h, budget.BankPosting{
			Destination: "savings",
			FITID:       "SAV-UTIL-1",
			Date:        "2026-05-18",
			Name:        "City Water Utility",
			Cents:       -6500,
		})
		if _, err := h.SaveMerchantRule(ctx, MerchantRule{
			ID:            "rule-water",
			Destination:   "savings",
			PayeeContains: "City Water",
			Category:      "utilities",
		}); err != nil {
			t.Fatalf("SaveMerchantRule water: %v", err)
		}

		scoped, err := h.WithStandingAuthorizationScope(StandingAuthorizationScope{
			ActorID:     "agent:bookkeeper",
			EvalInstant: func() time.Time { return time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("WithStandingAuthorizationScope: %v", err)
		}
		saCtx := func(key string) *StandingAuthContext {
			return &StandingAuthContext{
				GrantID:        "grant-spy-all",
				ActorID:        "agent:bookkeeper",
				IdempotencyKey: key,
			}
		}

		// Verify precondition NON-VACUOUSLY: close gates MUST be FAILING!
		preComp, preOpenExc, preBS := snapshotState()
		if preComp.CloseReady {
			t.Fatalf("precondition failed: fixture MUST have failing close gates (closeReady=false), got closeReady=true: %+v", preComp)
		}
		if !hasFindingCode(preComp, "missing_sync_coverage") {
			t.Fatalf("precondition failed: expected missing_sync_coverage finding, got %+v", preComp.Findings)
		}
		if !hasFindingCode(preComp, "merchant_rule_conflict") {
			t.Fatalf("precondition failed: expected merchant_rule_conflict finding, got %+v", preComp.Findings)
		}
		if preOpenExc < 1 {
			t.Fatalf("precondition failed: expected >= 1 active open exception, got %d", preOpenExc)
		}

		assertGate7AndOpenExcInvariant := func(opLabel string) (FinancialCompletenessReport, MonthlyCloseBalanceSheet) {
			t.Helper()
			if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) > 0 {
				t.Fatalf("%s triggered prohibited writes: %v", opLabel, v)
			}
			comp, openExc, bs := snapshotState()
			if comp.CloseReady || !hasFindingCode(comp, "missing_sync_coverage") || !hasFindingCode(comp, "merchant_rule_conflict") {
				t.Fatalf("%s altered Gate 7 completeness: closeReady=%t status=%s findings=%+v", opLabel, comp.CloseReady, comp.Status, comp.Findings)
			}
			if openExc < preOpenExc {
				t.Fatalf("%s reduced active openExceptions: %d -> %d", opLabel, preOpenExc, openExc)
			}
			return comp, bs
		}

		exercisedAllowOps := map[string]bool{}

		// 1. routine_proposal_commit ({"advisor-contact"} ONLY) under standing auth through recording spy
		exercisedAllowOps["commit-change-proposal"] = true
		advPayload, _ := json.Marshal(AdvisorContact{
			ID:         "adv-attorney-1",
			Role:       AdvisorRoleEstateAttorney,
			Name:       "Jamie Chen",
			Firm:       "Chen Estate Law",
			Email:      "jamie@example.com",
			LinkedRefs: []AssetRef{},
		})
		staged, err := h.StageChangeProposal(ctx, StageChangeProposalRequest{
			ID:          "prop-adv-inv",
			Title:       "Save attorney contact",
			ProposedBy:  "agent:bookkeeper",
			EffectiveAt: "2026-06-05",
			Operations: []ChangeProposalOperation{{
				Op:          ChangeProposalOpSaveAdvisorContact,
				TargetRef:   AuditLogTargetRef{Domain: "advisor-contact", KeyParts: []string{"adv-attorney-1"}},
				EffectiveAt: "2026-06-05",
				Payload:     advPayload,
			}},
		})
		if err != nil {
			t.Fatalf("StageChangeProposal advisor-contact: %v", err)
		}
		preAdvState, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatalf("StateSummary: %v", err)
		}
		spy.reset()
		if _, err := scoped.CommitChangeProposal(ctx, CommitChangeProposalRequest{
			ID:               staged.Proposal.Payload.ID,
			ExpectedRevision: staged.Proposal.Revision,
			EffectiveAt:      "2026-06-05",
			StandingAuth: &StandingAuthContext{
				GrantID:                "grant-spy-all",
				ActorID:                "agent:bookkeeper",
				ExpectedSnapshotDigest: preAdvState.Digest,
				IdempotencyKey:         "spy-commit-adv",
			},
		}); err != nil {
			t.Fatalf("scoped CommitChangeProposal advisor-contact: %v", err)
		}
		postAdvComp, postAdvBS := assertGate7AndOpenExcInvariant("commit-change-proposal(advisor-contact)")
		if postAdvComp.Status != preComp.Status {
			t.Fatalf("advisor-contact commit altered completeness status: %s -> %s", preComp.Status, postAdvComp.Status)
		}
		if d, ok := computeGrossBalanceSheetDelta(preBS, postAdvBS).Value(); !ok || d.Cents() != 0 {
			t.Fatalf("advisor-contact commit changed balance sheet: (%v, %t)", d, ok)
		}

		// 2. apply-merchant-rules (empty ruleIds, scope: "uncategorized") under standing auth through spy
		exercisedAllowOps["apply-merchant-rules"] = true
		//    (a) on conflicting destination "checking": fails closed on conflict, preserves Gate 7 conflict
		spy.reset()
		if _, err := scoped.ApplyMerchantRules(ctx, MerchantRuleApplyRequest{
			Destination:  "checking",
			Scope:        "uncategorized",
			StandingAuth: saCtx("spy-mr-conflict"),
		}); err == nil {
			t.Fatal("expected apply-merchant-rules on conflicting checking to fail on conflict")
		}
		_, postMRConflictBS := assertGate7AndOpenExcInvariant("apply-merchant-rules(conflict)")
		if d, ok := computeGrossBalanceSheetDelta(preBS, postMRConflictBS).Value(); !ok || d.Cents() != 0 {
			t.Fatalf("apply-merchant-rules(conflict) changed balance sheet: (%v, %t)", d, ok)
		}
		//    (b) on unambiguous destination "savings": commits cleanly with $0.00 balance-sheet delta
		spy.reset()
		mrApplied, err := scoped.ApplyMerchantRules(ctx, MerchantRuleApplyRequest{
			Destination:  "savings",
			Scope:        "uncategorized",
			StandingAuth: saCtx("spy-mr-savings"),
		})
		if err != nil || mrApplied.AppliedCount != 1 {
			t.Fatalf("apply-merchant-rules(savings) = (%+v, %v), want appliedCount=1", mrApplied, err)
		}
		_, postMRBS := assertGate7AndOpenExcInvariant("apply-merchant-rules(savings)")
		if d, ok := computeGrossBalanceSheetDelta(preBS, postMRBS).Value(); !ok || d.Cents() != 0 {
			t.Fatalf("apply-merchant-rules(savings) changed balance sheet: (%v, %t)", d, ok)
		}

		// 3. reconcile-household (applyTransferPairing: false, applyMerchantRules: false, syncExceptions: true) under standing auth through spy
		exercisedAllowOps["reconcile-household"] = true
		spy.reset()
		boolTrue := true
		boolFalse := false
		if _, err := scoped.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
			Period:               DateRange{From: "2026-05-01", Through: "2026-05-31"},
			AsOf:                 "2026-06-05",
			ApplyTransferPairing: &boolFalse,
			ApplyMerchantRules:   &boolFalse,
			SyncExceptions:       &boolTrue,
			StandingAuth:         saCtx("spy-rec-exc-only"),
		}); err != nil {
			t.Fatalf("scoped ReconcileHousehold(exception sync only): %v", err)
		}
		_, postRecBS := assertGate7AndOpenExcInvariant("reconcile-household(exception-sync-only)")
		if d, ok := computeGrossBalanceSheetDelta(preBS, postRecBS).Value(); !ok || d.Cents() != 0 {
			t.Fatalf("reconcile-household (exception sync only) changed balance sheet: (%v, %t)", d, ok)
		}

		// 4. Monetary allowlisted ops under standing auth through spy:
		//    (a) import-bank-statement
		exercisedAllowOps["import-bank-statement"] = true
		spy.reset()
		if _, err := scoped.ImportBankStatement(ctx, BankStatementRequest{
			BankID:      "110",
			AccountID:   "9901",
			Destination: "reserve",
			CSVMapping: &BankCSVMapping{
				Currency:        "USD",
				DateFormat:      "YYYY-MM-DD",
				DateColumn:      "Date",
				PayeeColumn:     "Payee",
				AmountColumn:    "Amount",
				ReferenceColumn: "Ref",
			},
			Statement:    "Date,Payee,Amount,Ref\n2026-05-25,Interest,12.50,RES-INT-1\n",
			StandingAuth: saCtx("spy-import-bank"),
		}); err != nil {
			t.Fatalf("scoped ImportBankStatement: %v", err)
		}
		assertGate7AndOpenExcInvariant("import-bank-statement")

		//    (b) import-brokerage-statement
		exercisedAllowOps["import-brokerage-statement"] = true
		spy.reset()
		if _, err := scoped.ImportBrokerageStatement(ctx, BrokerageStatementRequest{
			Account:  brokAcct.Account.ID,
			Revision: brokAcct.Revision,
			CSVMapping: &BrokerageCSVMapping{
				Currency:        "USD",
				DateFormat:      "YYYY-MM-DD",
				DateColumn:      "Date",
				ActionColumn:    "Action",
				AmountColumn:    "Amount",
				AmountFormat:    "currency",
				ReferenceColumn: "Ref",
			},
			Statement:    "Date,Action,Amount,Ref\n2026-05-28,interest,$15.25,SPY-INT-1\n",
			StandingAuth: saCtx("spy-import-brokerage"),
		}); err != nil {
			t.Fatalf("scoped ImportBrokerageStatement: %v", err)
		}
		assertGate7AndOpenExcInvariant("import-brokerage-statement")

		//    (c) ingest-normalized-batch (dryRun: false, coverageUpdate: nil)
		exercisedAllowOps["ingest-normalized-batch"] = true
		spy.reset()
		if _, err := scoped.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
			SourceID:    "src-checking-main",
			DryRun:      false,
			EffectiveAt: "2026-05-29",
			BankTransactions: []NormalizedBankTransaction{{
				ExternalRecordID: "spy-norm-tx-1",
				TargetRef:        "bank:checking",
				Status:           SourceRecordStatePosted,
				EffectiveDate:    "2026-05-29",
				Amount:           USDFromCents(-19_99),
				Payee:            "Bookstore",
				ObservedAt:       "2026-05-29T18:00:00Z",
			}},
			StandingAuth: saCtx("spy-ingest-norm"),
		}); err != nil {
			t.Fatalf("scoped IngestNormalizedBatch: %v", err)
		}
		assertGate7AndOpenExcInvariant("ingest-normalized-batch")

		//    (d) save-quotes (unheld VTI -> $0.00)
		exercisedAllowOps["save-quotes"] = true
		spy.reset()
		if _, err := scoped.SaveQuotesBatch(ctx, SaveQuotesRequest{
			Items: []QuoteObservation{{
				Symbol: "VTI",
				Price:  mustParseUnitPrice(t, "250.00"),
				AsOf:   time.Date(2026, 6, 5, 20, 0, 0, 0, time.UTC),
				Source: "test",
			}},
			StandingAuth: saCtx("spy-save-quotes"),
		}); err != nil {
			t.Fatalf("scoped SaveQuotesBatch: %v", err)
		}
		assertGate7AndOpenExcInvariant("save-quotes")

		//    (e) save-exchange-rates
		exercisedAllowOps["save-exchange-rates"] = true
		spy.reset()
		if _, err := scoped.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
			Rates: []StatementQuote{{
				BaseCurrency:  "EUR",
				QuoteCurrency: "USD",
				Rate:          "1.08",
				Date:          "2026-06-05",
				Source:        "test",
			}},
			StandingAuth: saCtx("spy-save-fx"),
		}); err != nil {
			t.Fatalf("scoped SaveExchangeRates: %v", err)
		}
		assertGate7AndOpenExcInvariant("save-exchange-rates")

		//    (f) pair-bank-transfers
		exercisedAllowOps["pair-bank-transfers"] = true
		previewPairs, err := h.PreviewBankTransferMatches(ctx, BankTransferMatchPreviewRequest{
			StartDate: "2026-05-01",
			EndDate:   "2026-05-31",
		})
		if err != nil {
			t.Fatalf("PreviewBankTransferMatches: %v", err)
		}
		if len(previewPairs.Candidates) != 1 {
			t.Fatalf("expected 1 transfer candidate, got %d", len(previewPairs.Candidates))
		}
		cand := previewPairs.Candidates[0]
		spy.reset()
		if _, err := scoped.PairBankTransfers(ctx, PairBankTransfersRequest{
			Pairs: []BankTransferPairInstruction{{
				TransferID: "xfer-chk-sav-1",
				Debit: BankTransferPairLegRef{
					Destination: cand.Debit.Destination,
					FITID:       cand.Debit.FITID,
					Revision:    cand.Debit.Revision,
				},
				Credit: BankTransferPairLegRef{
					Destination: cand.Credit.Destination,
					FITID:       cand.Credit.FITID,
					Revision:    cand.Credit.Revision,
				},
			}},
			StandingAuth: saCtx("spy-pair-xfer"),
		}); err != nil {
			t.Fatalf("scoped PairBankTransfers: %v", err)
		}
		assertGate7AndOpenExcInvariant("pair-bank-transfers")

		//    (g) reconcile-household with default flags (applyTransferPairing: true, applyMerchantRules: true, syncExceptions: true)
		spy.reset()
		if _, err := scoped.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
			Period:       DateRange{From: "2026-05-01", Through: "2026-05-31"},
			AsOf:         "2026-06-05",
			StandingAuth: saCtx("spy-rec-default"),
		}); err != nil {
			t.Fatalf("scoped ReconcileHousehold(default flags): %v", err)
		}
		assertGate7AndOpenExcInvariant("reconcile-household(default-flags)")

		// 5. close-month fails closed on the failing-gate fixture with zero prohibited writes
		//    (both manual unscoped and standing-authorized scoped paths).
		exercisedAllowOps["close-month"] = true
		spy.reset()
		_, closeErr := h.CloseMonth(ctx, CloseMonthRequest{
			Month:                        "2026-05",
			AsOf:                         "2026-06-05",
			RequireFinancialCompleteness: true,
		})
		if closeErr == nil {
			t.Fatal("expected CloseMonth to block on failing close gates")
		}
		if !errors.Is(closeErr, ErrInvalidInput) && !strings.Contains(closeErr.Error(), "blocking") && !strings.Contains(closeErr.Error(), "gate") && !strings.Contains(closeErr.Error(), "reconcil") && !strings.Contains(closeErr.Error(), "completeness") {
			t.Logf("CloseMonth blocked as expected with: %v", closeErr)
		}
		assertGate7AndOpenExcInvariant("close-month")

		spy.reset()
		if _, scopedCloseErr := scoped.CloseMonth(ctx, CloseMonthRequest{
			Month:                        "2026-05",
			RequireFinancialCompleteness: true,
			StandingAuth:                 saCtx("spy-close-month"),
		}); scopedCloseErr == nil {
			t.Fatal("expected standing-authorized CloseMonth to block on failing close gates")
		}
		if len(spy.snapshotWrites()) != 0 {
			t.Fatalf("blocked standing-authorized CloseMonth wrote %d records, want 0", len(spy.snapshotWrites()))
		}
		assertGate7AndOpenExcInvariant("scoped-close-month")

		// 5b. restate-month through spy: succeeds on drifted closed 2026-04 (Rev 2) with
		//     zero prohibited writes while preserving failing Gate 7 & openExceptions on 2026-05.
		exercisedAllowOps["restate-month"] = true
		preRestateState, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatalf("StateSummary before restate-month: %v", err)
		}
		spy.reset()
		restatedApr, err := scoped.RestateMonth(ctx, RestateMonthRequest{
			Month:            "2026-04",
			ExpectedRevision: "1",
			Reason:           "Spy fixture immaterial -$20.00 adjustment",
			StandingAuth: &StandingAuthContext{
				GrantID:                "grant-spy-all",
				ActorID:                "agent:bookkeeper",
				ExpectedSnapshotDigest: preRestateState.Digest,
				IdempotencyKey:         "spy-restate-apr",
			},
		})
		if err != nil {
			t.Fatalf("scoped RestateMonth(2026-04): %v", err)
		}
		if restatedApr.Target.Revision != "2" {
			t.Fatalf("scoped RestateMonth(2026-04) rev = %s, want 2", restatedApr.Target.Revision)
		}
		assertGate7AndOpenExcInvariant("restate-month")

		// 6. run-autonomous-cycle (dryRun: true and dryRun: false) through spy on failing-gate fixture:
		//    zero prohibited writes, zero acknowledged/snoozed exception writes, Gate 7 stays closeReady=false.
		exercisedAllowOps["run-autonomous-cycle"] = true
		spy.reset()
		dryCycleRes, err := scoped.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
			Month:        "2026-05",
			DryRun:       true,
			StandingAuth: saCtx("spy-cycle-dry"),
		})
		if err != nil {
			t.Fatalf("scoped RunAutonomousCycle(dryRun:true): %v", err)
		}
		if dryCycleRes.WritesPerformed || len(spy.snapshotWrites()) != 0 {
			t.Fatalf("dryRun RunAutonomousCycle wrote %d records, want 0", len(spy.snapshotWrites()))
		}
		assertGate7AndOpenExcInvariant("run-autonomous-cycle(dryRun:true)")

		spy.reset()
		writeCycleRes, err := scoped.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
			Month:        "2026-05",
			DryRun:       false,
			StandingAuth: saCtx("spy-cycle-write"),
		})
		if err != nil {
			t.Fatalf("scoped RunAutonomousCycle(dryRun:false): %v", err)
		}
		if writeCycleRes.Summary.CloseStatus == MonthlyCloseStatusClosed {
			t.Fatalf("failing-gate RunAutonomousCycle must not close month, got status=%s", writeCycleRes.Summary.CloseStatus)
		}
		assertGate7AndOpenExcInvariant("run-autonomous-cycle(dryRun:false)")

		// 7. Assert EVERY allow_class operation in planning/standing_auth_registry.go
		//    was exercised through the recording writer spy above.
		for _, opName := range StandingAuthRegisteredOps() {
			entry, ok := StandingAuthOpRegistryEntry(opName)
			if !ok || entry.Disposition != StandingAuthDispositionAllowClass {
				continue
			}
			if !exercisedAllowOps[opName] {
				t.Errorf("allow_class op %q was not exercised by TestStandingAuthAllowlistCollectionAndGateInvariance", opName)
			}
		}
	})
}
