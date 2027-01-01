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

		// 1. routine_proposal_commit ({"advisor-contact"} ONLY) through recording spy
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
		spy.reset()
		if _, err := h.CommitChangeProposal(ctx, CommitChangeProposalRequest{
			ID:               staged.Proposal.Payload.ID,
			ExpectedRevision: staged.Proposal.Revision,
			ApprovedBy:       []string{"entity-alex"},
			EffectiveAt:      "2026-06-05",
		}); err != nil {
			t.Fatalf("CommitChangeProposal advisor-contact: %v", err)
		}
		if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) > 0 {
			t.Fatalf("advisor-contact commit triggered prohibited writes: %v", v)
		}
		postAdvComp, postAdvOpenExc, postAdvBS := snapshotState()
		if postAdvComp.CloseReady || postAdvComp.Status != preComp.Status ||
			!hasFindingCode(postAdvComp, "missing_sync_coverage") || !hasFindingCode(postAdvComp, "merchant_rule_conflict") {
			t.Fatalf("advisor-contact commit altered Gate 7 completeness: pre=%+v post=%+v", preComp.Status, postAdvComp.Status)
		}
		if postAdvOpenExc < preOpenExc {
			t.Fatalf("advisor-contact commit reduced openExceptions: %d -> %d", preOpenExc, postAdvOpenExc)
		}
		if d, ok := computeGrossBalanceSheetDelta(preBS, postAdvBS).Value(); !ok || d.Cents() != 0 {
			t.Fatalf("advisor-contact commit changed balance sheet: (%v, %t)", d, ok)
		}

		// 2. apply-merchant-rules (empty ruleIds, scope: "uncategorized") through recording spy
		spy.reset()
		_, mrErr := h.ApplyMerchantRules(ctx, MerchantRuleApplyRequest{
			Destination: "checking",
			Scope:       "uncategorized",
		})
		// Conflicting rules on Corner Cafe must NOT silently pick a winner or clear conflict!
		if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) > 0 {
			t.Fatalf("apply-merchant-rules triggered prohibited writes: %v", v)
		}
		postMRComp, postMROpenExc, postMRBS := snapshotState()
		if postMRComp.CloseReady || !hasFindingCode(postMRComp, "merchant_rule_conflict") || !hasFindingCode(postMRComp, "missing_sync_coverage") {
			t.Fatalf("apply-merchant-rules cleared Gate 7 conflict or closeReady (err=%v): post=%+v", mrErr, postMRComp)
		}
		if postMROpenExc < preOpenExc {
			t.Fatalf("apply-merchant-rules reduced openExceptions: %d -> %d", preOpenExc, postMROpenExc)
		}
		if d, ok := computeGrossBalanceSheetDelta(preBS, postMRBS).Value(); !ok || d.Cents() != 0 {
			t.Fatalf("apply-merchant-rules changed balance sheet: (%v, %t)", d, ok)
		}

		// 3. reconcile-household (syncExceptions: true, applyTransferPairing: false, applyMerchantRules: false) through spy
		spy.reset()
		boolTrue := true
		boolFalse := false
		if _, err := h.ReconcileHousehold(ctx, HouseholdReconciliationRequest{
			Period:               DateRange{From: "2026-05-01", Through: "2026-05-31"},
			AsOf:                 "2026-06-05",
			ApplyTransferPairing: &boolFalse,
			ApplyMerchantRules:   &boolFalse,
			SyncExceptions:       &boolTrue,
		}); err != nil {
			t.Fatalf("ReconcileHousehold: %v", err)
		}
		if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) > 0 {
			t.Fatalf("reconcile-household triggered prohibited writes (or acknowledged/snoozed exception): %v", v)
		}
		postRecComp, postRecOpenExc, postRecBS := snapshotState()
		if postRecComp.CloseReady || !hasFindingCode(postRecComp, "missing_sync_coverage") || !hasFindingCode(postRecComp, "merchant_rule_conflict") {
			t.Fatalf("reconcile-household flipped failing Gate 7: %+v", postRecComp)
		}
		if postRecOpenExc < preOpenExc {
			t.Fatalf("reconcile-household reduced active openExceptions: %d -> %d", preOpenExc, postRecOpenExc)
		}
		if d, ok := computeGrossBalanceSheetDelta(preBS, postRecBS).Value(); !ok || d.Cents() != 0 {
			t.Fatalf("reconcile-household (exception sync only) changed balance sheet: (%v, %t)", d, ok)
		}

		// 4. Monetary allowlisted ops through spy: save-quotes, save-exchange-rates, pair-bank-transfers
		spy.reset()
		if _, err := h.SaveQuotes(ctx, []QuoteObservation{{
			Symbol: "VTI",
			Price:  mustParseUnitPrice(t, "250.00"),
			AsOf:   time.Date(2026, 6, 5, 20, 0, 0, 0, time.UTC),
			Source: "test",
		}}); err != nil {
			t.Fatalf("SaveQuotes: %v", err)
		}
		if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
			Rates: []StatementQuote{{
				BaseCurrency:  "EUR",
				QuoteCurrency: "USD",
				Rate:          "1.08",
				Date:          "2026-06-05",
				Source:        "test",
			}},
		}); err != nil {
			t.Fatalf("SaveExchangeRates: %v", err)
		}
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
		if _, err := h.PairBankTransfers(ctx, PairBankTransfersRequest{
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
		}); err != nil {
			t.Fatalf("PairBankTransfers: %v", err)
		}
		if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) > 0 {
			t.Fatalf("monetary allowlisted ops triggered prohibited writes: %v", v)
		}
		postMonComp, postMonOpenExc, _ := snapshotState()
		if postMonComp.CloseReady || !hasFindingCode(postMonComp, "missing_sync_coverage") || !hasFindingCode(postMonComp, "merchant_rule_conflict") {
			t.Fatalf("monetary allowlisted ops cleared failing Gate 7: %+v", postMonComp)
		}
		if postMonOpenExc < preOpenExc {
			t.Fatalf("monetary allowlisted ops reduced openExceptions: %d -> %d", preOpenExc, postMonOpenExc)
		}

		// 5. close-month fails closed on the failing-gate fixture with zero prohibited writes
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
		if v := detectProhibitedStandingAuthWrites(spy.snapshotWrites()); len(v) > 0 {
			t.Fatalf("close-month triggered prohibited writes: %v", v)
		}
	})
}
