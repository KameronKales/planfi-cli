package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	v6AutonomousActorID = "agent:v6-autonomous"
	v6AutonomousGrantID = "grant-v6-autonomous"

	// Exact-cent Chen-Patel Family ledger constants (PRD §4.2 & §5.2).
	v6OpeningCheckingCents       int64 = 18000_00  // $18,000.00
	v6OpeningSavingsCents        int64 = 32000_00  // $32,000.00
	v6OpeningCashCents           int64 = 50000_00  // $50,000.00
	v6OpeningEscrowCents         int64 = 2400_00   // $2,400.00
	v6OpeningBrokTaxableCents    int64 = 100000_00 // $100,000.00 (400 VTI @ $240 + $4,000 cash)
	v6Opening401kMayaCents       int64 = 150000_00 // $150,000.00 (625 VTI @ $240)
	v6OpeningIRAMayaCents        int64 = 50000_00  // $50,000.00 (250 VXUS @ $60 + 500 BND @ $70)
	v6OpeningHSAFamilyCents      int64 = 12000_00  // $12,000.00 (50 VTI @ $240)
	v6HomeMarketValueCents       int64 = 600000_00 // $600,000.00 explicit market value
	v6HomePurchasePriceCents     int64 = 580000_00 // $580,000.00 deliberately != market value
	v6OpeningMortgageCents       int64 = 400000_00 // $400,000.00
	v6OpeningAutoLoanCents       int64 = 20000_00  // $20,000.00
	v6OpeningNetWorthCents       int64 = 544400_00 // $544,400.00 (54,440,000 cents)
	v6MonthlyOperatingDeltaCents int64 = 8300_00   // +$8,300.00 flat-quote monthly operating delta
	v6Month3VTIMTMDeltaCents     int64 = 2150_00   // +$2,150.00 (1,075 VTI shares * +$2.00)
)

var (
	v6ErrInjectedStoreFault  = errors.New("injected autonomous lifecycle store fault")
	v6AllCompletenessDomains = []string{
		planning.CompletenessDomainCheckingSavings,
		planning.CompletenessDomainCreditCards,
		planning.CompletenessDomainBrokerage,
		planning.CompletenessDomainRetirement,
		planning.CompletenessDomainHSA,
		planning.CompletenessDomainPayroll,
		planning.CompletenessDomainLoans,
		planning.CompletenessDomainBudget,
	}
)

// autonomousVerificationMetrics is the test-only deterministic verification
// metrics contract (PRD §4.1) aggregated across all 15 V6 autonomous scenarios.
type autonomousVerificationMetrics struct {
	SuiteVersion                         int   `json:"suiteVersion"`                         // 1
	ScenariosTotal                       int   `json:"scenariosTotal"`                       // 15
	ScenariosPassed                      int   `json:"scenariosPassed"`                      // 15
	ZeroTouchCloseSucceeded              int   `json:"zeroTouchCloseSucceeded"`              // 6
	ZeroTouchCloseAttempted              int   `json:"zeroTouchCloseAttempted"`              // 6
	ZeroTouchCloseRateBps                int   `json:"zeroTouchCloseRateBps"`                // 10000 (100.00%)
	DuplicateCanonicalActivityCount      int   `json:"duplicateCanonicalActivityCount"`      // 0
	UnauthorizedMutationCount            int   `json:"unauthorizedMutationCount"`            // 0
	MaxReconciledUnexplainedVarianceCent int64 `json:"maxReconciledUnexplainedVarianceCent"` // 0 ($0.00)
	HistoricalReproducibilityBps         int   `json:"historicalReproducibilityBps"`         // 10000 (100.00%)
	LLMCalls                             int   `json:"llmCalls"`                             // 0
	ExternalNetworkCalls                 int   `json:"externalNetworkCalls"`                 // 0
}

func newAutonomousVerificationMetrics() *autonomousVerificationMetrics {
	return &autonomousVerificationMetrics{
		SuiteVersion:                 1,
		ScenariosTotal:               15,
		HistoricalReproducibilityBps: 10000,
	}
}

func (m *autonomousVerificationMetrics) recordScenarioPass() {
	m.ScenariosPassed++
}

func (m *autonomousVerificationMetrics) recordZeroTouchClose(succeeded bool) {
	m.ZeroTouchCloseAttempted++
	if succeeded {
		m.ZeroTouchCloseSucceeded++
	}
	m.recomputeRate()
}

func (m *autonomousVerificationMetrics) recordUnexplainedVariance(cents int64) {
	if cents < 0 {
		cents = -cents
	}
	if cents > m.MaxReconciledUnexplainedVarianceCent {
		m.MaxReconciledUnexplainedVarianceCent = cents
	}
}

func (m *autonomousVerificationMetrics) recomputeRate() {
	if m.ZeroTouchCloseAttempted <= 0 {
		m.ZeroTouchCloseRateBps = 0
		return
	}
	m.ZeroTouchCloseRateBps = (m.ZeroTouchCloseSucceeded * 10000) / m.ZeroTouchCloseAttempted
}

func (m *autonomousVerificationMetrics) validateStrict() error {
	if m.SuiteVersion != 1 {
		return fmt.Errorf("suiteVersion = %d, want 1", m.SuiteVersion)
	}
	if m.ScenariosTotal != 15 {
		return fmt.Errorf("scenariosTotal = %d, want 15", m.ScenariosTotal)
	}
	if m.ScenariosPassed != m.ScenariosTotal {
		return fmt.Errorf("scenariosPassed = %d, want %d", m.ScenariosPassed, m.ScenariosTotal)
	}
	if m.ZeroTouchCloseAttempted != 6 || m.ZeroTouchCloseSucceeded != 6 || m.ZeroTouchCloseRateBps != 10000 {
		return fmt.Errorf("zeroTouchClose = %d/%d (%d bps), want 6/6 (10000 bps)",
			m.ZeroTouchCloseSucceeded, m.ZeroTouchCloseAttempted, m.ZeroTouchCloseRateBps)
	}
	if m.DuplicateCanonicalActivityCount != 0 {
		return fmt.Errorf("duplicateCanonicalActivityCount = %d, want 0", m.DuplicateCanonicalActivityCount)
	}
	if m.UnauthorizedMutationCount != 0 {
		return fmt.Errorf("unauthorizedMutationCount = %d, want 0", m.UnauthorizedMutationCount)
	}
	if m.MaxReconciledUnexplainedVarianceCent != 0 {
		return fmt.Errorf("maxReconciledUnexplainedVarianceCent = %d, want 0", m.MaxReconciledUnexplainedVarianceCent)
	}
	if m.HistoricalReproducibilityBps != 10000 {
		return fmt.Errorf("historicalReproducibilityBps = %d, want 10000", m.HistoricalReproducibilityBps)
	}
	if m.LLMCalls != 0 {
		return fmt.Errorf("llmCalls = %d, want 0", m.LLMCalls)
	}
	if m.ExternalNetworkCalls != 0 {
		return fmt.Errorf("externalNetworkCalls = %d, want 0", m.ExternalNetworkCalls)
	}
	return nil
}

func (m *autonomousVerificationMetrics) assertStrict(t *testing.T) {
	t.Helper()
	m.recomputeRate()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal autonomousVerificationMetrics: %v", err)
	}
	t.Logf("V6 autonomousVerificationMetrics: %s", raw)
	if err := m.validateStrict(); err != nil {
		t.Fatalf("strict autonomy metrics failed: %v", err)
	}
}

// v6USDPtr returns a pointer to a planning.USD parsed via familyBrainUSD.
func v6USDPtr(t *testing.T, amount string) *planning.USD {
	t.Helper()
	u := familyBrainUSD(t, amount)
	return &u
}

func v6IntPtr(v int) *int    { return &v }
func v6BoolPtr(v bool) *bool { return &v }

func v6RealEstateMarketValues(t *testing.T) map[string]planning.USD {
	t.Helper()
	return map[string]planning.USD{
		"home-primary": familyBrainUSD(t, "600000.00"),
	}
}

func v6PinnedUTC(year, month, day, hour, min, sec int) time.Time {
	return time.Date(year, time.Month(month), day, hour, min, sec, 0, time.UTC)
}

// v6MonthBounds returns ("2026-MM", "2026-MM-01", "2026-MM-<lastDay>") using
// familyJourneyLastDay from cmd/planfi/family_journey_test.go.
func v6MonthBounds(month int) (string, string, string) {
	lastDay := familyJourneyLastDay(month)
	mm := fmt.Sprintf("%02d", month)
	return fmt.Sprintf("2026-%s", mm),
		fmt.Sprintf("2026-%s-01", mm),
		fmt.Sprintf("2026-%s-%02d", mm, lastDay)
}

// v6MonthCloseInstant returns the pinned day-2 America/New_York close instant
// for month 1..6 (2026-01..2026-06), crossing the EST (UTC-5) -> EDT (UTC-4)
// DST transition between 2026-03-02 and 2026-04-02.
func v6MonthCloseInstant(month int) time.Time {
	switch month {
	case 1:
		return v6PinnedUTC(2026, 2, 2, 5, 0, 0) // 2026-02-02 00:00 EST
	case 2:
		return v6PinnedUTC(2026, 3, 2, 5, 0, 0) // 2026-03-02 00:00 EST
	case 3:
		return v6PinnedUTC(2026, 4, 2, 4, 0, 0) // 2026-04-02 00:00 EDT
	case 4:
		return v6PinnedUTC(2026, 5, 2, 4, 0, 0) // 2026-05-02 00:00 EDT
	case 5:
		return v6PinnedUTC(2026, 6, 2, 4, 0, 0) // 2026-06-02 00:00 EDT
	case 6:
		return v6PinnedUTC(2026, 7, 2, 4, 0, 0) // 2026-07-02 00:00 EDT
	default:
		nextMonth := month + 1
		hour := 4
		if nextMonth <= 3 || nextMonth >= 12 {
			hour = 5
		}
		return v6PinnedUTC(2026, nextMonth, 2, hour, 0, 0)
	}
}

func v6StandingAuthContext(idempotencyKey string) *planning.StandingAuthContext {
	return &planning.StandingAuthContext{
		GrantID:        v6AutonomousGrantID,
		ActorID:        v6AutonomousActorID,
		IdempotencyKey: idempotencyKey,
	}
}

// v6FaultInjectingStore wraps any household.Store via planning.WithStore so
// Scenario 9 can abort Update mid-transaction and verify atomic rollback.
type v6FaultInjectingStore struct {
	inner household.Store

	mu                sync.Mutex
	failOnUpdateCall  int // 1-based Update call index to fail after callback runs; 0 = disabled
	failOnPutInUpdate int // 1-based Put index inside an Update callback to fail; 0 = disabled
	updateCalls       int
	putCalls          int
	faultsTriggered   int
}

func newV6FaultInjectingStore(inner household.Store) *v6FaultInjectingStore {
	return &v6FaultInjectingStore{inner: inner}
}

func (s *v6FaultInjectingStore) ArmFailOnUpdate(callIndex int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failOnUpdateCall = callIndex
	s.failOnPutInUpdate = 0
	s.updateCalls = 0
	s.putCalls = 0
}

func (s *v6FaultInjectingStore) ArmFailOnPut(putIndex int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failOnUpdateCall = 0
	s.failOnPutInUpdate = putIndex
	s.updateCalls = 0
	s.putCalls = 0
}

func (s *v6FaultInjectingStore) Disarm() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failOnUpdateCall = 0
	s.failOnPutInUpdate = 0
}

func (s *v6FaultInjectingStore) FaultsTriggered() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.faultsTriggered
}

func (s *v6FaultInjectingStore) View(ctx context.Context, fn func(household.Reader) error) error {
	return s.inner.View(ctx, fn)
}

func (s *v6FaultInjectingStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	s.mu.Lock()
	s.updateCalls++
	callNum := s.updateCalls
	failUpdateAt := s.failOnUpdateCall
	failPutAt := s.failOnPutInUpdate
	s.mu.Unlock()

	return s.inner.Update(ctx, func(w household.Writer) error {
		fw := &v6FaultInjectingWriter{
			Writer:    w,
			store:     s,
			failPutAt: failPutAt,
		}
		if err := fn(fw); err != nil {
			return err
		}
		if failUpdateAt > 0 && callNum == failUpdateAt {
			s.mu.Lock()
			s.faultsTriggered++
			s.mu.Unlock()
			return v6ErrInjectedStoreFault
		}
		return nil
	})
}

func (s *v6FaultInjectingStore) Close() error {
	return s.inner.Close()
}

type v6FaultInjectingWriter struct {
	household.Writer
	store     *v6FaultInjectingStore
	failPutAt int
}

func (w *v6FaultInjectingWriter) Put(k household.Key, v []byte) error {
	w.store.mu.Lock()
	w.store.putCalls++
	putNum := w.store.putCalls
	w.store.mu.Unlock()

	if w.failPutAt > 0 && putNum == w.failPutAt {
		w.store.mu.Lock()
		w.store.faultsTriggered++
		w.store.mu.Unlock()
		return v6ErrInjectedStoreFault
	}
	return w.Writer.Put(k, v)
}

// openV6FaultInjectedSQLiteHousehold opens dbPath via storage.OpenStore, wraps
// it in v6FaultInjectingStore, and returns a *planning.Household via
// planning.WithStore (zero production test hooks).
func openV6FaultInjectedSQLiteHousehold(t *testing.T, ctx context.Context, dbPath string) (*planning.Household, *v6FaultInjectingStore) {
	t.Helper()
	rawStore, err := storage.OpenStore(ctx, dbPath)
	if err != nil {
		t.Fatalf("storage.OpenStore(%s): %v", dbPath, err)
	}
	wrapped := newV6FaultInjectingStore(rawStore)
	h, err := planning.WithStore(wrapped)
	if err != nil {
		_ = wrapped.Close()
		t.Fatalf("planning.WithStore: %v", err)
	}
	t.Cleanup(func() {
		_ = h.Close()
	})
	return h, wrapped
}

// v6MonthFlowOptions configures optional variations for reusable monthly flow
// ingestion (e.g., Month 3 VTI $240 -> $242 MTM, quiet savings, or omitting
// operator reconciliations for outage/discrepancy scenarios).
type v6MonthFlowOptions struct {
	ApplyMonth3VTIMTM     bool // VTI $240.00 -> $242.00 (+$2,150.00 across 1,075 shares)
	SkipSavingsActivity   bool // keep bank:savings zero-activity (Scenario 13)
	SkipBankReconcile     bool // skip FinishBankReconciliation on checking/savings/cards
	SkipBudgetReconcile   bool // skip ReconcileMonth
	SkipSyncCoverage      bool // skip unscoped operator RecordSyncCoverage
	SyncCoverageSyncedAt  string
	SyncCoverageThrough   string
	SyncCoverageEffective string
}

// v6AutonomousFixture encapsulates one isolated Chen-Patel Family SQLite
// household along with running exact-cent balances across months 1..6.
type v6AutonomousFixture struct {
	DBPath string

	CheckingCents      int64
	SavingsCents       int64
	HouseholdCashCents int64
	MortgagePrincipal  int64
	MortgageEscrow     int64
	AutoLoanPrincipal  int64
	BrokCashCents      int64
	K401CashCents      int64
	HSACashCents       int64
	VTIPriceCents      int64 // 240_00 initially; 242_00 after Month 3 MTM
}

func (f *v6AutonomousFixture) OpenOperator(t *testing.T, ctx context.Context) *planning.Household {
	t.Helper()
	h, err := planning.Open(ctx, f.DBPath)
	if err != nil {
		t.Fatalf("planning.Open(%s): %v", f.DBPath, err)
	}
	return h
}

func (f *v6AutonomousFixture) OpenScopedAgent(t *testing.T, ctx context.Context, evalInstant time.Time) (*planning.Household, *planning.Household, *atomic.Int32) {
	t.Helper()
	base := f.OpenOperator(t, ctx)
	var calls atomic.Int32
	scoped, err := base.WithStandingAuthorizationScope(planning.StandingAuthorizationScope{
		ActorID: v6AutonomousActorID,
		EvalInstant: func() time.Time {
			calls.Add(1)
			return evalInstant
		},
	})
	if err != nil {
		_ = base.Close()
		t.Fatalf("WithStandingAuthorizationScope: %v", err)
	}
	return base, scoped, &calls
}

// seedAutonomousHouseholdFixture seeds all 11 persisted household domains for
// the synthetic "Chen-Patel Family" (2026-01-01 opening net worth exact
// $544,400.00 / 54,440,000 cents) inside an isolated t.TempDir() SQLite store.
func seedAutonomousHouseholdFixture(t *testing.T) *v6AutonomousFixture {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "chen-patel-v6.sqlite")

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open sqlite fixture: %v", err)
	}
	defer func() {
		if closeErr := h.Close(); closeErr != nil {
			t.Fatalf("close sqlite fixture: %v", closeErr)
		}
	}()

	// 1. Ownership entities & estate instrument (will-chen-patel-2026).
	for _, entity := range []planning.HouseholdEntity{
		{ID: "entity-maya", Kind: planning.HouseholdEntityPerson, DisplayName: "Maya Chen"},
		{ID: "entity-dev", Kind: planning.HouseholdEntityPerson, DisplayName: "Dev Patel"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload:     entity,
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", entity.ID, err)
		}
	}
	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.EstateInstrument{
			ID:          "will-chen-patel-2026",
			Kind:        planning.EstateInstrumentWill,
			SubjectRefs: []planning.AssetRef{"entity:entity-maya", "entity:entity-dev"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleExecutor, EntityRef: "entity:entity-maya", Priority: 1},
				{Role: planning.EstateRoleExecutor, EntityRef: "entity:entity-dev", Priority: 1},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEstateInstrument(will-chen-patel-2026): %v", err)
	}

	// 2. Deposit opening cash ($18,000 checking + $32,000 savings = $50,000.00).
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", familyBrainUSD(t, "50000.00"), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}

	// 3. Credit cards (card:visa-rewards, card:amex-groceries) + meadow-grocer rule.
	for _, card := range []planning.SaveCardRequest{
		{ID: "visa-rewards", Name: "Visa Rewards", ClosingDay: 25, PaymentDay: 20},
		{ID: "amex-groceries", Name: "Amex Groceries", ClosingDay: 26, PaymentDay: 21},
	} {
		if _, err := h.SaveCard(ctx, card); err != nil {
			t.Fatalf("SaveCard(%s): %v", card.ID, err)
		}
	}
	if _, err := h.SaveMerchantRule(ctx, planning.MerchantRule{
		ID:            "meadow-grocer",
		Destination:   "amex-groceries",
		PayeeContains: "Meadow Market",
		Category:      "groceries",
	}); err != nil {
		t.Fatalf("SaveMerchantRule(meadow-grocer): %v", err)
	}

	// 4. Four investment accounts + opening quotes (2026-01-01).
	brokLot := &planning.BrokerageLot{ID: "lot-vti-brok", Acquired: "2025-01-15"}
	brokLot.SetQuantity(mustShareQuantity(t, "400"))

	for _, acct := range []planning.InvestmentAccount{
		{
			ID:          "brok-taxable",
			Name:        "Chen-Patel Taxable Brokerage",
			Owners:      []string{"Maya Chen", "Dev Patel"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(familyBrainUSD(t, "100000.00")),
			Holdings: []planning.InvestmentHolding{
				{
					Name:       "Vanguard Total Stock Market ETF",
					Symbol:     "VTI",
					Value:      familyBrainUSD(t, "96000.00"),
					CostBasis:  v6USDPtr(t, "88000.00"),
					AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity,
					Lot:        brokLot,
				},
				{
					Name:       "Settlement Cash",
					Value:      familyBrainUSD(t, "4000.00"),
					AssetClass: planning.RebalancingHoldingsAssetClassKindCash,
				},
			},
		},
		{
			ID:          "401k-maya",
			Name:        "Maya 401(k)",
			Owners:      []string{"Maya Chen"},
			Institution: "Fidelity",
			Kind:        "401k",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(familyBrainUSD(t, "150000.00")),
			Holdings: []planning.InvestmentHolding{
				{
					Name:       "Vanguard Total Stock Market ETF",
					Symbol:     "VTI",
					Value:      familyBrainUSD(t, "150000.00"),
					AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity,
				},
			},
		},
		{
			ID:          "ira-maya",
			Name:        "Maya Traditional IRA",
			Owners:      []string{"Maya Chen"},
			Institution: "Vanguard",
			Kind:        "traditional-ira",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(familyBrainUSD(t, "50000.00")),
			Holdings: []planning.InvestmentHolding{
				{
					Name:       "Vanguard Total International Stock ETF",
					Symbol:     "VXUS",
					Value:      familyBrainUSD(t, "15000.00"),
					AssetClass: planning.RebalancingHoldingsAssetClassKindIntlEquity,
				},
				{
					Name:       "Vanguard Total Bond Market ETF",
					Symbol:     "BND",
					Value:      familyBrainUSD(t, "35000.00"),
					AssetClass: planning.RebalancingHoldingsAssetClassKindBonds,
				},
			},
		},
		{
			ID:          "hsa-family",
			Name:        "Chen-Patel Family HSA",
			Owners:      []string{"Maya Chen"},
			Institution: "Fidelity",
			Kind:        "hsa",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(familyBrainUSD(t, "12000.00")),
			Holdings: []planning.InvestmentHolding{
				{
					Name:       "Vanguard Total Stock Market ETF",
					Symbol:     "VTI",
					Value:      familyBrainUSD(t, "12000.00"),
					AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity,
				},
			},
		},
	} {
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
			t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
		}
	}

	// OwnershipEdge (edge-ira-beneficiary: target account:ira-maya, primary beneficiary entity:entity-dev 10000 bps).
	if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.OwnershipEdge{
			AssetRef: "account:ira-maya",
			CurrentTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleIndividual,
				HolderRefs: []planning.AssetRef{"entity:entity-maya"},
			},
			TargetTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleIndividual,
				HolderRefs: []planning.AssetRef{"entity:entity-maya"},
			},
			FundingStatus: planning.OwnershipFundingIntentionallyOutside,
			Owners:        []planning.OwnershipShare{{EntityRef: "entity:entity-maya", Bps: 10000}},
			Beneficiaries: planning.BeneficiaryDesignations{
				Applicability: planning.BeneficiaryApplicabilityDesignated,
				Primary:       []planning.OwnershipShare{{EntityRef: "entity:entity-dev", Bps: 10000}},
			},
			TransferEvidence: planning.TransferEvidenceNone,
			VerifiedAsOf:     "2026-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveOwnershipEdge(account:ira-maya): %v", err)
	}

	// Opening quotes on 2026-01-01 (VTI $240, VXUS $60, BND $70).
	openQuoteAsOf := v6PinnedUTC(2026, 1, 1, 21, 0, 0)
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "VTI", Price: mustUnitPrice(t, "240.00"), AsOf: openQuoteAsOf, Source: "synthetic-v6"},
		{Symbol: "VXUS", Price: mustUnitPrice(t, "60.00"), AsOf: openQuoteAsOf, Source: "synthetic-v6"},
		{Symbol: "BND", Price: mustUnitPrice(t, "70.00"), AsOf: openQuoteAsOf, Source: "synthetic-v6"},
	}); err != nil {
		t.Fatalf("SaveQuotes(opening): %v", err)
	}

	// 5. Real estate property + two lender loans (mortgage-home with $2,400 escrow + auto-ev).
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:               "mortgage-home",
		Date:             "2026-01-01",
		Principal:        familyBrainUSD(t, "400000.00"),
		OpeningEscrow:    v6USDPtr(t, "2400.00"),
		AutopayAccountID: "checking",
	}); err != nil {
		t.Fatalf("SaveLenderLoan(mortgage-home): %v", err)
	}
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:               "auto-ev",
		Date:             "2026-01-01",
		Principal:        familyBrainUSD(t, "20000.00"),
		AutopayAccountID: "checking",
	}); err != nil {
		t.Fatalf("SaveLenderLoan(auto-ev): %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home-primary",
			Name:                      "Chen-Patel Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Maya Chen & Dev Patel",
			PurchaseDate:              "2024-06-15",
			PurchasePrice:             planning.USDFromCents(v6HomePurchasePriceCents),
			PrimaryResidenceStartDate: "2024-06-15",
			PrimaryResidenceEndDate:   "2026-12-31",
			LenderLoanID:              "mortgage-home",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty(home-primary): %v", err)
	}

	// 6. Recurring budget entries (income & scheduled expenses).
	for _, entry := range []planning.Entry{
		{ID: "salary-maya", Name: "Maya Monthly Net Pay", Kind: "income", Frequency: "monthly", StartDate: "2026-01-10", Amount: familyBrainUSD(t, "5100.00")},
		{ID: "salary-dev", Name: "Dev Monthly Net Pay", Kind: "income", Frequency: "monthly", StartDate: "2026-01-10", Amount: familyBrainUSD(t, "4400.00")},
		{ID: "mortgage-home-bill", Name: "Primary Mortgage Payment", Kind: "expense", Category: "housing", Frequency: "monthly", StartDate: "2026-01-05", Amount: familyBrainUSD(t, "2600.00")},
		{ID: "auto-ev-bill", Name: "EV Auto Loan Payment", Kind: "expense", Category: "auto", Frequency: "monthly", StartDate: "2026-01-12", Amount: familyBrainUSD(t, "450.00")},
		{ID: "fiber-internet", Name: "Fiber Internet", Kind: "expense", Category: "utilities", Frequency: "monthly", StartDate: "2026-01-08", Amount: familyBrainUSD(t, "120.00")},
		{ID: "family-insurance", Name: "Household Insurance Premium", Kind: "expense", Category: "insurance", Frequency: "monthly", StartDate: "2026-01-18", Amount: familyBrainUSD(t, "250.00")},
	} {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatalf("SaveEntry(%s): %v", entry.ID, err)
		}
	}

	// 7. Four active InsurancePolicy records.
	for _, pol := range []planning.InsurancePolicy{
		{
			ID:                "pol-home-primary",
			Kind:              planning.InsurancePolicyHome,
			Carrier:           "Harbor Mutual",
			PolicyNumber:      "HM-HOME-2026",
			EmployerSponsored: false,
			InsuredEntityID:   "entity-maya",
			OwnerEntityID:     "entity-maya",
			LinkedAssetRef:    "property:home-primary",
			CoverageAmount:    familyBrainUSD(t, "650000.00"),
			Deductible:        familyBrainUSD(t, "2500.00"),
			AnnualPremium:     familyBrainUSD(t, "1400.00"),
			RenewalDate:       "2026-12-31",
		},
		{
			ID:                "pol-auto-family",
			Kind:              planning.InsurancePolicyAuto,
			Carrier:           "Harbor Mutual",
			PolicyNumber:      "HM-AUTO-2026",
			EmployerSponsored: false,
			InsuredEntityID:   "entity-dev",
			OwnerEntityID:     "entity-dev",
			CoverageAmount:    familyBrainUSD(t, "500000.00"),
			Deductible:        familyBrainUSD(t, "1000.00"),
			AnnualPremium:     familyBrainUSD(t, "1100.00"),
			RenewalDate:       "2026-12-31",
		},
		{
			ID:                "pol-umbrella-1m",
			Kind:              planning.InsurancePolicyUmbrella,
			Carrier:           "Harbor Mutual",
			PolicyNumber:      "HM-UMB-2026",
			EmployerSponsored: false,
			InsuredEntityID:   "entity-maya",
			OwnerEntityID:     "entity-maya",
			CoverageAmount:    familyBrainUSD(t, "1000000.00"),
			Deductible:        familyBrainUSD(t, "0.00"),
			AnnualPremium:     familyBrainUSD(t, "280.00"),
			RenewalDate:       "2026-12-31",
		},
		{
			ID:                "pol-term-life-maya",
			Kind:              planning.InsurancePolicyTermLife,
			Carrier:           "Northstar Life",
			PolicyNumber:      "NL-TERM-2026",
			EmployerSponsored: false,
			InsuredEntityID:   "entity-maya",
			OwnerEntityID:     "entity-maya",
			CoverageAmount:    familyBrainUSD(t, "1500000.00"),
			Deductible:        familyBrainUSD(t, "0.00"),
			AnnualPremium:     familyBrainUSD(t, "720.00"),
			RenewalDate:       "2026-12-31",
			TermEndDate:       "2046-01-01",
			Beneficiaries: &planning.PolicyBeneficiaries{
				Primary: []planning.PolicyBeneficiaryShare{{EntityID: "entity-dev", Bps: 10000}},
			},
		},
	} {
		if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
			EffectiveAt: "2026-01-01",
			Payload:     pol,
		}); err != nil {
			t.Fatalf("SaveInsurancePolicy(%s): %v", pol.ID, err)
		}
	}

	// 8. HouseholdMandate (cashReserveFloor: $30,000.00 default healthy baseline).
	if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    familyBrainUSD(t, "30000.00"),
			CashReserveTarget:   familyBrainUSD(t, "45000.00"),
			MonthlyInvestTarget: familyBrainUSD(t, "2500.00"),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7500, BandBps: 1000},
				{AssetClass: "intl_equity", TargetBps: 1000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 1500, BandBps: 500},
			},
			MaxSingleStockBps:           2000,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder: []string{
				planning.TaxPriorityEmergencyCash,
				planning.TaxPriority401kMatch,
				planning.TaxPriorityHSA,
				planning.TaxPriorityTaxableBrokerage,
			},
			AlertMaterialityUSD: familyBrainUSD(t, "500.00"),
			FamilyPriorities:    []string{"Maintain 6-month cash reserve", "Automate monthly savings"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	// 9. Five DataSources (two payroll, bank+cards with 3-day transactions freshness, brokerage, loans).
	for _, ds := range []planning.DataSource{
		{
			ID:               "src-payroll-maya",
			Name:             "Maya Payroll Feed",
			Kind:             planning.DataSourceKindPayrollExport,
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainPayroll},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Bindings: []planning.AccountSourceBinding{{
				TargetRef:         "entity:entity-maya",
				ExternalAccountID: "pay-maya-001",
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainPayroll},
				DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainPayroll: 10},
			}},
		},
		{
			ID:               "src-payroll-dev",
			Name:             "Dev Payroll Feed",
			Kind:             planning.DataSourceKindPayrollExport,
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainPayroll},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Bindings: []planning.AccountSourceBinding{{
				TargetRef:         "entity:entity-dev",
				ExternalAccountID: "pay-dev-001",
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainPayroll},
				DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainPayroll: 10},
			}},
		},
		{
			ID:   "src-bank-main",
			Name: "Chen-Patel Primary Bank & Card Aggregator",
			Kind: planning.DataSourceKindAggregator,
			SupportedDomains: []planning.DataSourceDomain{
				planning.DataSourceDomainTransactions,
				planning.DataSourceDomainBalances,
				planning.DataSourceDomainStatements,
			},
			ValuationPolicy: planning.ValuationPolicyObserved,
			DomainPolicies: map[planning.DataSourceDomain]planning.DomainFreshnessPolicy{
				planning.DataSourceDomainTransactions: {MaxStaleDays: v6IntPtr(3)},
			},
			Bindings: []planning.AccountSourceBinding{
				{
					TargetRef:         "bank:checking",
					ExternalAccountID: "ext-bank-checking",
					BankAccountKind:   planning.BankAccountKindDeposit,
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions, planning.DataSourceDomainBalances},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainTransactions: 10,
						planning.DataSourceDomainBalances:     10,
					},
				},
				{
					TargetRef:         "bank:savings",
					ExternalAccountID: "ext-bank-savings",
					BankAccountKind:   planning.BankAccountKindDeposit,
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions, planning.DataSourceDomainBalances},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainTransactions: 10,
						planning.DataSourceDomainBalances:     10,
					},
				},
				{
					TargetRef:         "bank:visa-rewards",
					ExternalAccountID: "ext-card-visa-tx",
					BankAccountKind:   planning.BankAccountKindCreditCard,
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions, planning.DataSourceDomainBalances},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainTransactions: 10,
						planning.DataSourceDomainBalances:     10,
					},
				},
				{
					TargetRef:         "bank:amex-groceries",
					ExternalAccountID: "ext-card-amex-tx",
					BankAccountKind:   planning.BankAccountKindCreditCard,
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions, planning.DataSourceDomainBalances},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainTransactions: 10,
						planning.DataSourceDomainBalances:     10,
					},
				},
				{
					TargetRef:         "card:visa-rewards",
					ExternalAccountID: "ext-card-visa-stmt",
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainStatements},
					DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainStatements: 10},
				},
				{
					TargetRef:         "card:amex-groceries",
					ExternalAccountID: "ext-card-amex-stmt",
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainStatements},
					DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainStatements: 10},
				},
			},
		},
		{
			ID:   "src-brokerage-main",
			Name: "Chen-Patel Investment & Retirement Feed",
			Kind: planning.DataSourceKindBrokerExport,
			SupportedDomains: []planning.DataSourceDomain{
				planning.DataSourceDomainHoldings,
				planning.DataSourceDomainBalances,
				planning.DataSourceDomainPrices,
			},
			ValuationPolicy: planning.ValuationPolicyObserved,
			DomainPolicies: map[planning.DataSourceDomain]planning.DomainFreshnessPolicy{
				planning.DataSourceDomainPrices: {GlobalAuthorityRank: v6IntPtr(10)},
			},
			Bindings: []planning.AccountSourceBinding{
				{
					TargetRef:         "account:brok-taxable",
					ExternalAccountID: "ext-brok-taxable",
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainHoldings, planning.DataSourceDomainBalances},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainHoldings: 10,
						planning.DataSourceDomainBalances: 10,
					},
				},
				{
					TargetRef:         "account:401k-maya",
					ExternalAccountID: "ext-401k-maya",
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainHoldings, planning.DataSourceDomainBalances},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainHoldings: 10,
						planning.DataSourceDomainBalances: 10,
					},
				},
				{
					TargetRef:         "account:ira-maya",
					ExternalAccountID: "ext-ira-maya",
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainHoldings, planning.DataSourceDomainBalances},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainHoldings: 10,
						planning.DataSourceDomainBalances: 10,
					},
				},
				{
					TargetRef:         "account:hsa-family",
					ExternalAccountID: "ext-hsa-family",
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainHoldings, planning.DataSourceDomainBalances},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainHoldings: 10,
						planning.DataSourceDomainBalances: 10,
					},
				},
			},
		},
		{
			ID:               "src-loans-main",
			Name:             "Chen-Patel Mortgage & Auto Loan Feed",
			Kind:             planning.DataSourceKindStatementFile,
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainLiabilities},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Bindings: []planning.AccountSourceBinding{
				{
					TargetRef:         "loan:mortgage-home",
					ExternalAccountID: "ext-loan-mortgage",
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainLiabilities},
					DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainLiabilities: 10},
				},
				{
					TargetRef:         "loan:auto-ev",
					ExternalAccountID: "ext-loan-auto",
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainLiabilities},
					DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainLiabilities: 10},
				},
			},
		},
	} {
		if _, err := h.SaveDataSource(ctx, planning.SaveDataSourceRequest{
			EffectiveAt: "2026-01-01",
			Payload:     ds,
		}); err != nil {
			t.Fatalf("SaveDataSource(%s): %v", ds.ID, err)
		}
	}

	// 10. ClosePolicy (America/New_York, days 2/5/10, quoteMaxAgeDays 7).
	if _, err := h.SaveClosePolicy(ctx, v6PinnedUTC(2026, 1, 1, 12, 0, 0), planning.SaveClosePolicyRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.ClosePolicy{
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

	// 11. StandingAuthorization (grant-v6-autonomous, per-class limits per PRD §4.2).
	if _, err := h.SaveStandingAuthorization(ctx, planning.SaveStandingAuthorizationRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.StandingAuthorization{
			ID:               v6AutonomousGrantID,
			Title:            "Chen-Patel V6 Autonomous Monthly Operations Grant",
			AuthorizedActors: []string{v6AutonomousActorID},
			Limits: map[planning.StandingAuthorizationClass]planning.StandingAuthorizationClassLimit{
				planning.StandingAuthClassStatementIngestion: {
					Single:     v6USDPtr(t, "25000.00"),
					Cumulative: v6USDPtr(t, "60000.00"),
				},
				planning.StandingAuthClassQuoteUpdate: {
					Single:     v6USDPtr(t, "5000.00"),
					Cumulative: v6USDPtr(t, "10000.00"),
				},
				planning.StandingAuthClassTransferPairing: {
					Single:     v6USDPtr(t, "100.00"),
					Cumulative: v6USDPtr(t, "250.00"),
				},
				planning.StandingAuthClassImmaterialRestatement: {
					Single:     v6USDPtr(t, "50.00"),
					Cumulative: v6USDPtr(t, "75.00"),
				},
				planning.StandingAuthClassMonthlyClose:                {},
				planning.StandingAuthClassMerchantRuleApplication:     {},
				planning.StandingAuthClassReconciliationExceptionSync: {},
				planning.StandingAuthClassRoutineProposalCommit:       {},
			},
			CumulativePeriod:  planning.StandingAuthPeriodMonthly,
			EffectiveFrom:     "2026-01-01",
			ExpiresAt:         "2026-12-31",
			ProhibitedActions: planning.StandingAuthPermanentProhibitedActions(),
			ApprovedBy:        []string{"entity-maya", "entity-dev"},
		},
	}); err != nil {
		t.Fatalf("SaveStandingAuthorization: %v", err)
	}

	return &v6AutonomousFixture{
		DBPath:             dbPath,
		CheckingCents:      v6OpeningCheckingCents,
		SavingsCents:       v6OpeningSavingsCents,
		HouseholdCashCents: v6OpeningCashCents,
		MortgagePrincipal:  v6OpeningMortgageCents,
		MortgageEscrow:     v6OpeningEscrowCents,
		AutoLoanPrincipal:  v6OpeningAutoLoanCents,
		BrokCashCents:      4000_00,
		K401CashCents:      0,
		HSACashCents:       0,
		VTIPriceCents:      240_00,
	}
}

// recordAllSyncCoverage establishes complete SyncCoverage across all 5
// DataSources and every bound domain/target via an unscoped operator handle
// (honoring ADR-0007 INV-0007-02 / INV-0007-08).
func recordAllSyncCoverage(
	t *testing.T,
	ctx context.Context,
	h *planning.Household,
	fromDate, throughDate, syncedAt, effectiveAt string,
	skipTargets map[planning.SourceTargetRef]bool,
) {
	t.Helper()
	type covEntry struct {
		sourceID string
		domain   planning.DataSourceDomain
		target   planning.SourceTargetRef
	}
	entries := []covEntry{
		{"src-payroll-maya", planning.DataSourceDomainPayroll, "entity:entity-maya"},
		{"src-payroll-dev", planning.DataSourceDomainPayroll, "entity:entity-dev"},
		{"src-bank-main", planning.DataSourceDomainTransactions, "bank:checking"},
		{"src-bank-main", planning.DataSourceDomainBalances, "bank:checking"},
		{"src-bank-main", planning.DataSourceDomainTransactions, "bank:savings"},
		{"src-bank-main", planning.DataSourceDomainBalances, "bank:savings"},
		{"src-bank-main", planning.DataSourceDomainTransactions, "bank:visa-rewards"},
		{"src-bank-main", planning.DataSourceDomainBalances, "bank:visa-rewards"},
		{"src-bank-main", planning.DataSourceDomainTransactions, "bank:amex-groceries"},
		{"src-bank-main", planning.DataSourceDomainBalances, "bank:amex-groceries"},
		{"src-bank-main", planning.DataSourceDomainStatements, "card:visa-rewards"},
		{"src-bank-main", planning.DataSourceDomainStatements, "card:amex-groceries"},
		{"src-brokerage-main", planning.DataSourceDomainHoldings, "account:brok-taxable"},
		{"src-brokerage-main", planning.DataSourceDomainBalances, "account:brok-taxable"},
		{"src-brokerage-main", planning.DataSourceDomainHoldings, "account:401k-maya"},
		{"src-brokerage-main", planning.DataSourceDomainBalances, "account:401k-maya"},
		{"src-brokerage-main", planning.DataSourceDomainHoldings, "account:ira-maya"},
		{"src-brokerage-main", planning.DataSourceDomainBalances, "account:ira-maya"},
		{"src-brokerage-main", planning.DataSourceDomainHoldings, "account:hsa-family"},
		{"src-brokerage-main", planning.DataSourceDomainBalances, "account:hsa-family"},
		{"src-loans-main", planning.DataSourceDomainLiabilities, "loan:mortgage-home"},
		{"src-loans-main", planning.DataSourceDomainLiabilities, "loan:auto-ev"},
	}
	for _, e := range entries {
		if skipTargets[e.target] {
			continue
		}
		if _, err := h.RecordSyncCoverage(ctx, planning.RecordSyncCoverageRequest{
			SourceID:       e.sourceID,
			Domain:         e.domain,
			TargetRef:      e.target,
			Status:         planning.SyncCoverageStatusComplete,
			CoveredFrom:    fromDate,
			CoveredThrough: throughDate,
			LastSyncedAt:   syncedAt,
			EffectiveAt:    effectiveAt,
		}); err != nil {
			t.Fatalf("RecordSyncCoverage(%s %s %s): %v", e.sourceID, e.domain, e.target, err)
		}
	}
}

// ingestMonthFlows ingests one complete month of Chen-Patel Family activity
// (dual payroll with exact-cent conservation, checking/savings/card/brokerage
// flows, loan payment splits, investment flows + end-of-month valuations +
// fresh quotes) and optionally runs unscoped operator bank/budget
// reconciliation and sync coverage. Flat quotes yield exact +$8,300.00 net
// worth delta; setting ApplyMonth3VTIMTM adds exact +$2,150.00 VTI MTM across
// 1,075 shares (+$10,450.00 total).
func (f *v6AutonomousFixture) ingestMonthFlows(t *testing.T, ctx context.Context, h *planning.Household, month int, opts v6MonthFlowOptions) {
	t.Helper()
	monthKey, monthStart, monthEnd := v6MonthBounds(month)
	mm := fmt.Sprintf("%02d", month)
	obsAt := monthEnd + "T22:00:00Z"

	// 1. Dual payroll observations on day 10 (exact-cent conservation).
	payrollDate := fmt.Sprintf("2026-%s-10", mm)
	if res, err := h.IngestNormalizedBatch(ctx, planning.IngestNormalizedBatchRequest{
		SourceID:   "src-payroll-maya",
		ImportedAt: obsAt,
		PayrollObservations: []planning.NormalizedPayrollObservation{{
			ExternalRecordID:   fmt.Sprintf("pay-maya-%s", monthKey),
			TargetRef:          "entity:entity-maya",
			EffectiveDate:      payrollDate,
			Employer:           "Northstar Systems",
			GrossPay:           familyBrainUSD(t, "8500.00"),
			NetPay:             familyBrainUSD(t, "5100.00"),
			FederalTaxWithheld: v6USDPtr(t, "1250.00"),
			StateTaxWithheld:   v6USDPtr(t, "350.00"),
			SocialSecurityTax:  v6USDPtr(t, "380.00"),
			MedicareTax:        v6USDPtr(t, "120.00"),
			PreTaxRetirement:   v6USDPtr(t, "1000.00"),
			HSAContribution:    v6USDPtr(t, "300.00"),
			ObservedAt:         obsAt,
		}},
	}); err != nil || !res.Ready {
		t.Fatalf("IngestNormalizedBatch(payroll-maya %s): ready=%t err=%v items=%+v", monthKey, res.Ready, err, res.Items)
	}
	if res, err := h.IngestNormalizedBatch(ctx, planning.IngestNormalizedBatchRequest{
		SourceID:   "src-payroll-dev",
		ImportedAt: obsAt,
		PayrollObservations: []planning.NormalizedPayrollObservation{{
			ExternalRecordID:   fmt.Sprintf("pay-dev-%s", monthKey),
			TargetRef:          "entity:entity-dev",
			EffectiveDate:      payrollDate,
			Employer:           "Harbor Analytics",
			GrossPay:           familyBrainUSD(t, "6500.00"),
			NetPay:             familyBrainUSD(t, "4400.00"),
			FederalTaxWithheld: v6USDPtr(t, "880.00"),
			StateTaxWithheld:   v6USDPtr(t, "240.00"),
			SocialSecurityTax:  v6USDPtr(t, "290.00"),
			MedicareTax:        v6USDPtr(t, "90.00"),
			PreTaxRetirement:   v6USDPtr(t, "600.00"),
			ObservedAt:         obsAt,
		}},
	}); err != nil || !res.Ready {
		t.Fatalf("IngestNormalizedBatch(payroll-dev %s): ready=%t err=%v items=%+v", monthKey, res.Ready, err, res.Items)
	}

	// 2. Bank & card transactions + card statements via src-bank-main.
	// Payroll arrives on day 10; checking->brokerage transfer is on day 25
	// (15 days apart so $1,000 401k payroll flow never collides with $1,000 brokerage flow).
	txns := []planning.NormalizedBankTransaction{
		{ExternalRecordID: fmt.Sprintf("chk-mort-%s", monthKey), TargetRef: "bank:checking", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-05", mm), Amount: familyBrainUSD(t, "-2600.00"), Payee: "Harbor Mortgage Servicer", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("chk-pay-maya-%s", monthKey), TargetRef: "bank:checking", Status: planning.SourceRecordStatePosted, EffectiveDate: payrollDate, Amount: familyBrainUSD(t, "5100.00"), Payee: "Northstar Systems Payroll", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("chk-pay-dev-%s", monthKey), TargetRef: "bank:checking", Status: planning.SourceRecordStatePosted, EffectiveDate: payrollDate, Amount: familyBrainUSD(t, "4400.00"), Payee: "Harbor Analytics Payroll", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("chk-auto-%s", monthKey), TargetRef: "bank:checking", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-12", mm), Amount: familyBrainUSD(t, "-450.00"), Payee: "EV Auto Finance", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("chk-ins-%s", monthKey), TargetRef: "bank:checking", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-18", mm), Amount: familyBrainUSD(t, "-250.00"), Payee: "Harbor Mutual Insurance", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("chk-visa-pay-%s", monthKey), TargetRef: "bank:checking", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-20", mm), Amount: familyBrainUSD(t, "-750.00"), Payee: "Visa Rewards Payment", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("chk-amex-pay-%s", monthKey), TargetRef: "bank:checking", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-21", mm), Amount: familyBrainUSD(t, "-650.00"), Payee: "Amex Groceries Payment", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("chk-brok-%s", monthKey), TargetRef: "bank:checking", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-25", mm), Amount: familyBrainUSD(t, "-1000.00"), Payee: "Vanguard Taxable Contribution", ObservedAt: obsAt},
		// Credit card charges + full payment credits -> $0.00 closing card balances.
		{ExternalRecordID: fmt.Sprintf("visa-fiber-%s", monthKey), TargetRef: "bank:visa-rewards", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-08", mm), Amount: familyBrainUSD(t, "-120.00"), Payee: "Fiber Internet Autopay", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("visa-travel-%s", monthKey), TargetRef: "bank:visa-rewards", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-14", mm), Amount: familyBrainUSD(t, "-630.00"), Payee: "City Transit & Utilities", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("visa-pay-in-%s", monthKey), TargetRef: "bank:visa-rewards", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-20", mm), Amount: familyBrainUSD(t, "750.00"), Payee: "Payment Thank You", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("amex-groc-%s", monthKey), TargetRef: "bank:amex-groceries", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-15", mm), Amount: familyBrainUSD(t, "-650.00"), Payee: "Meadow Market #104", ObservedAt: obsAt},
		{ExternalRecordID: fmt.Sprintf("amex-pay-in-%s", monthKey), TargetRef: "bank:amex-groceries", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-21", mm), Amount: familyBrainUSD(t, "650.00"), Payee: "Online Payment Thank You", ObservedAt: obsAt},
	}

	checkingDelta := int64(3800_00)
	savingsDelta := int64(0)
	if !opts.SkipSavingsActivity {
		txns = append(txns,
			planning.NormalizedBankTransaction{ExternalRecordID: fmt.Sprintf("chk-sav-out-%s", monthKey), TargetRef: "bank:checking", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-16", mm), Amount: familyBrainUSD(t, "-1500.00"), Payee: "Transfer to High-Yield Savings", ObservedAt: obsAt},
			planning.NormalizedBankTransaction{ExternalRecordID: fmt.Sprintf("sav-chk-in-%s", monthKey), TargetRef: "bank:savings", Status: planning.SourceRecordStatePosted, EffectiveDate: fmt.Sprintf("2026-%s-16", mm), Amount: familyBrainUSD(t, "1500.00"), Payee: "Transfer from Checking", ObservedAt: obsAt},
		)
		checkingDelta = 2300_00
		savingsDelta = 1500_00
	}

	f.CheckingCents += checkingDelta
	f.SavingsCents += savingsDelta
	f.HouseholdCashCents += 3800_00 // internal transfer nets to $0.00

	nextMM := fmt.Sprintf("%02d", month+1)
	cardStmts := []planning.NormalizedCardStatement{
		{
			ExternalRecordID:   fmt.Sprintf("stmt-visa-%s", monthKey),
			TargetRef:          "card:visa-rewards",
			StatementCloseDate: fmt.Sprintf("2026-%s-25", mm),
			PaymentDate:        fmt.Sprintf("2026-%s-20", nextMM),
			StatementBalance:   familyBrainUSD(t, "0.00"),
			ObservedAt:         obsAt,
		},
		{
			ExternalRecordID:   fmt.Sprintf("stmt-amex-%s", monthKey),
			TargetRef:          "card:amex-groceries",
			StatementCloseDate: fmt.Sprintf("2026-%s-26", mm),
			PaymentDate:        fmt.Sprintf("2026-%s-21", nextMM),
			StatementBalance:   familyBrainUSD(t, "0.00"),
			ObservedAt:         obsAt,
		},
	}

	bankRes, err := h.IngestNormalizedBatch(ctx, planning.IngestNormalizedBatchRequest{
		SourceID:         "src-bank-main",
		ImportedAt:       obsAt,
		BankTransactions: txns,
		CardStatements:   cardStmts,
	})
	if err != nil || !bankRes.Ready {
		t.Fatalf("IngestNormalizedBatch(bank %s): ready=%t err=%v items=%+v", monthKey, bankRes.Ready, err, bankRes.Items)
	}

	// 3. Attribute loan payments (principal/interest/escrow splits) on checking postings.
	mortPosting := v6FindBankPosting(t, ctx, h, monthKey, "checking", "Harbor Mortgage Servicer")
	autoPosting := v6FindBankPosting(t, ctx, h, monthKey, "checking", "EV Auto Finance")
	if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
		LoanID:      "mortgage-home",
		Destination: "checking",
		FITID:       mortPosting.FITID,
		Revision:    mortPosting.Revision,
		Principal:   familyBrainUSD(t, "800.00"),
		Interest:    familyBrainUSD(t, "1400.00"),
		Escrow:      v6USDPtr(t, "400.00"),
	}); err != nil {
		t.Fatalf("RecordLoanPayment(mortgage-home %s): %v", monthKey, err)
	}
	if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
		LoanID:      "auto-ev",
		Destination: "checking",
		FITID:       autoPosting.FITID,
		Revision:    autoPosting.Revision,
		Principal:   familyBrainUSD(t, "400.00"),
		Interest:    familyBrainUSD(t, "50.00"),
	}); err != nil {
		t.Fatalf("RecordLoanPayment(auto-ev %s): %v", monthKey, err)
	}
	f.MortgagePrincipal -= 800_00
	f.MortgageEscrow += 400_00
	f.AutoLoanPrincipal -= 400_00

	// Liability balance observations confirming exact updated loan principal & escrow.
	escrowUSD := planning.USDFromCents(f.MortgageEscrow)
	if loanRes, err := h.IngestNormalizedBatch(ctx, planning.IngestNormalizedBatchRequest{
		SourceID:   "src-loans-main",
		ImportedAt: obsAt,
		LiabilityBalances: []planning.NormalizedLiabilityBalance{
			{
				ExternalRecordID: fmt.Sprintf("liab-mort-%s", monthKey),
				TargetRef:        "loan:mortgage-home",
				EffectiveDate:    monthEnd,
				RemainingBalance: planning.USDFromCents(f.MortgagePrincipal),
				EscrowBalance:    &escrowUSD,
				ObservedAt:       obsAt,
			},
			{
				ExternalRecordID: fmt.Sprintf("liab-auto-%s", monthKey),
				TargetRef:        "loan:auto-ev",
				EffectiveDate:    monthEnd,
				RemainingBalance: planning.USDFromCents(f.AutoLoanPrincipal),
				ObservedAt:       obsAt,
			},
		},
	}); err != nil || !loanRes.Ready {
		t.Fatalf("IngestNormalizedBatch(loans %s): ready=%t err=%v items=%+v", monthKey, loanRes.Ready, err, loanRes.Items)
	}

	// 4. Investment flows (payroll 401k + HSA on day 10; checking->brok on day 25).
	for _, flow := range []planning.InvestmentFlow{
		{ID: fmt.Sprintf("flow-401k-maya-%s", monthKey), Date: payrollDate, ToAccount: "401k-maya", Amount: familyBrainUSD(t, "1000.00")},
		{ID: fmt.Sprintf("flow-401k-dev-%s", monthKey), Date: payrollDate, ToAccount: "401k-maya", Amount: familyBrainUSD(t, "600.00")},
		{ID: fmt.Sprintf("flow-hsa-maya-%s", monthKey), Date: payrollDate, ToAccount: "hsa-family", Amount: familyBrainUSD(t, "300.00")},
		{ID: fmt.Sprintf("flow-brok-%s", monthKey), Date: fmt.Sprintf("2026-%s-25", mm), ToAccount: "brok-taxable", Amount: familyBrainUSD(t, "1000.00")},
	} {
		if _, err := h.SaveInvestmentFlow(ctx, flow); err != nil {
			t.Fatalf("SaveInvestmentFlow(%s): %v", flow.ID, err)
		}
	}
	f.BrokCashCents += 1000_00
	f.K401CashCents += 1600_00
	f.HSACashCents += 300_00

	if opts.ApplyMonth3VTIMTM {
		f.VTIPriceCents = 242_00
	}

	// 5. End-of-month investment account valuations + fresh quotes via src-brokerage-main.
	vtiPriceStr := familyJourneyUSDDecimal(planning.USDFromCents(f.VTIPriceCents))
	brokVTICents := 400 * f.VTIPriceCents
	k401VTICents := 625 * f.VTIPriceCents
	hsaVTICents := 50 * f.VTIPriceCents

	brokLot := &planning.BrokerageLot{ID: "lot-vti-brok", Acquired: "2025-01-15"}
	brokLot.SetQuantity(mustShareQuantity(t, "400"))

	k401Holdings := []planning.InvestmentHolding{{
		Name:       "Vanguard Total Stock Market ETF",
		Symbol:     "VTI",
		Value:      planning.USDFromCents(k401VTICents),
		AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity,
	}}
	if f.K401CashCents > 0 {
		k401Holdings = append(k401Holdings, planning.InvestmentHolding{
			Name:       "Contribution Cash Sweep",
			Value:      planning.USDFromCents(f.K401CashCents),
			AssetClass: planning.RebalancingHoldingsAssetClassKindCash,
		})
	}
	hsaHoldings := []planning.InvestmentHolding{{
		Name:       "Vanguard Total Stock Market ETF",
		Symbol:     "VTI",
		Value:      planning.USDFromCents(hsaVTICents),
		AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity,
	}}
	if f.HSACashCents > 0 {
		hsaHoldings = append(hsaHoldings, planning.InvestmentHolding{
			Name:       "Contribution Cash Sweep",
			Value:      planning.USDFromCents(f.HSACashCents),
			AssetClass: planning.RebalancingHoldingsAssetClassKindCash,
		})
	}

	brokRes, err := h.IngestNormalizedBatch(ctx, planning.IngestNormalizedBatchRequest{
		SourceID:   "src-brokerage-main",
		ImportedAt: obsAt,
		AccountValuations: []planning.NormalizedAccountValuation{
			{
				ExternalRecordID: fmt.Sprintf("val-brok-%s", monthKey),
				TargetRef:        "account:brok-taxable",
				EffectiveDate:    monthEnd,
				Balance:          planning.USDFromCents(brokVTICents + f.BrokCashCents),
				Holdings: []planning.InvestmentHolding{
					{
						Name:       "Vanguard Total Stock Market ETF",
						Symbol:     "VTI",
						Value:      planning.USDFromCents(brokVTICents),
						CostBasis:  v6USDPtr(t, "88000.00"),
						AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity,
						Lot:        brokLot,
					},
					{
						Name:       "Settlement Cash",
						Value:      planning.USDFromCents(f.BrokCashCents),
						AssetClass: planning.RebalancingHoldingsAssetClassKindCash,
					},
				},
				ObservedAt: obsAt,
			},
			{
				ExternalRecordID: fmt.Sprintf("val-401k-%s", monthKey),
				TargetRef:        "account:401k-maya",
				EffectiveDate:    monthEnd,
				Balance:          planning.USDFromCents(k401VTICents + f.K401CashCents),
				Holdings:         k401Holdings,
				ObservedAt:       obsAt,
			},
			{
				ExternalRecordID: fmt.Sprintf("val-ira-%s", monthKey),
				TargetRef:        "account:ira-maya",
				EffectiveDate:    monthEnd,
				Balance:          familyBrainUSD(t, "50000.00"),
				Holdings: []planning.InvestmentHolding{
					{Name: "Vanguard Total International Stock ETF", Symbol: "VXUS", Value: familyBrainUSD(t, "15000.00"), AssetClass: planning.RebalancingHoldingsAssetClassKindIntlEquity},
					{Name: "Vanguard Total Bond Market ETF", Symbol: "BND", Value: familyBrainUSD(t, "35000.00"), AssetClass: planning.RebalancingHoldingsAssetClassKindBonds},
				},
				ObservedAt: obsAt,
			},
			{
				ExternalRecordID: fmt.Sprintf("val-hsa-%s", monthKey),
				TargetRef:        "account:hsa-family",
				EffectiveDate:    monthEnd,
				Balance:          planning.USDFromCents(hsaVTICents + f.HSACashCents),
				Holdings:         hsaHoldings,
				ObservedAt:       obsAt,
			},
		},
		Quotes: []planning.NormalizedQuote{
			{ExternalRecordID: fmt.Sprintf("q-vti-%s", monthKey), Symbol: "VTI", Price: mustUnitPrice(t, vtiPriceStr), AsOf: obsAt, ObservedAt: obsAt},
			{ExternalRecordID: fmt.Sprintf("q-vxus-%s", monthKey), Symbol: "VXUS", Price: mustUnitPrice(t, "60.00"), AsOf: obsAt, ObservedAt: obsAt},
			{ExternalRecordID: fmt.Sprintf("q-bnd-%s", monthKey), Symbol: "BND", Price: mustUnitPrice(t, "70.00"), AsOf: obsAt, ObservedAt: obsAt},
		},
	})
	if err != nil || !brokRes.Ready {
		t.Fatalf("IngestNormalizedBatch(brokerage %s): ready=%t err=%v items=%+v", monthKey, brokRes.Ready, err, brokRes.Items)
	}

	// 6. Unscoped operator reconciliations (honoring ADR-0007).
	if !opts.SkipBankReconcile {
		f.reconcileMonthRegisters(t, ctx, h, month)
	}
	if !opts.SkipBudgetReconcile {
		if _, err := h.ReconcileMonth(ctx, monthKey, planning.USDFromCents(f.HouseholdCashCents), ""); err != nil {
			t.Fatalf("ReconcileMonth(%s): %v", monthKey, err)
		}
	}
	if !opts.SkipSyncCoverage {
		through := opts.SyncCoverageThrough
		if through == "" {
			through = monthEnd
		}
		syncedAt := opts.SyncCoverageSyncedAt
		if syncedAt == "" {
			syncedAt = obsAt
		}
		effAt := opts.SyncCoverageEffective
		if effAt == "" {
			effAt = through
		}
		recordAllSyncCoverage(t, ctx, h, monthStart, through, syncedAt, effAt, nil)
	}
}

func v6FindBankPosting(t *testing.T, ctx context.Context, h *planning.Household, monthKey, destination, payeeSubstr string) planning.AttributedBankPosting {
	t.Helper()
	rep, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: monthKey})
	if err != nil {
		t.Fatalf("CategorySpending(%s): %v", monthKey, err)
	}
	for _, p := range rep.Postings {
		if p.Destination == destination && strings.Contains(p.Payee, payeeSubstr) {
			return p
		}
	}
	t.Fatalf("posting not found in %s for destination=%q payee~=%q (count=%d)", monthKey, destination, payeeSubstr, len(rep.Postings))
	return planning.AttributedBankPosting{}
}

func (f *v6AutonomousFixture) reconcileMonthRegisters(t *testing.T, ctx context.Context, h *planning.Household, month int) {
	t.Helper()
	_, _, monthEnd := v6MonthBounds(month)
	zero := familyBrainUSD(t, "0.00")
	chkClose := planning.USDFromCents(f.CheckingCents)
	savClose := planning.USDFromCents(f.SavingsCents)

	type recSpec struct {
		dest    string
		opening *planning.DatedCash
		close   *planning.USD
	}
	specs := []recSpec{
		{dest: "checking", close: &chkClose},
		{dest: "savings", close: &savClose},
		{dest: "visa-rewards", close: &zero},
		{dest: "amex-groceries", close: &zero},
	}
	if month == 1 {
		specs[0].opening = &planning.DatedCash{Date: "2026-01-01", Amount: familyBrainUSD(t, "18000.00")}
		specs[1].opening = &planning.DatedCash{Date: "2026-01-01", Amount: familyBrainUSD(t, "32000.00")}
		specs[2].opening = &planning.DatedCash{Date: "2026-01-01", Amount: zero}
		specs[3].opening = &planning.DatedCash{Date: "2026-01-01", Amount: zero}
	}
	for _, spec := range specs {
		if _, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
			Destination: spec.dest,
			Date:        monthEnd,
			Opening:     spec.opening,
			BankClose:   spec.close,
		}); err != nil {
			t.Fatalf("FinishBankReconciliation(%s %s): %v", spec.dest, monthEnd, err)
		}
	}
}

// v6CLIEnvelope matches the standard `planfi --json` response envelope.
type v6CLIEnvelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func runV6CLIJSON(t *testing.T, ctx context.Context, dbPath, stdin string, args ...string) (v6CLIEnvelope, error) {
	t.Helper()
	var out bytes.Buffer
	fullArgs := append([]string{"--json", "--db", dbPath}, args...)
	runErr := cli.Run(ctx, fullArgs, strings.NewReader(stdin), &out)
	var env v6CLIEnvelope
	if out.Len() > 0 {
		if err := json.Unmarshal(out.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal CLI JSON envelope (%v): %v\nraw:\n%s", fullArgs, err, out.String())
		}
	}
	return env, runErr
}

func runV6ScopedCLIJSON(t *testing.T, ctx context.Context, dbPath, actor, asOf, op, stdin string) (v6CLIEnvelope, error) {
	t.Helper()
	return runV6CLIJSON(
		t, ctx, dbPath, stdin,
		"--standing-auth-actor", actor,
		"--standing-auth-as-of", asOf,
		"ops", op,
	)
}

func v6MCPToolCallRPC(t *testing.T, id int, op string, request any) string {
	t.Helper()
	args := map[string]any{"operation": op}
	if request != nil {
		args["request"] = request
	}
	raw, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "planfi_run_op",
			"arguments": args,
		},
	})
	if err != nil {
		t.Fatalf("marshal MCP RPC (%s): %v", op, err)
	}
	return string(raw)
}

func runV6MCPRequests(t *testing.T, ctx context.Context, dbPath string, mcpFlags []string, requests []string) []mcp.Response {
	t.Helper()
	initLine := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"v6-test","version":"1.0"}}}`
	notifLine := `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	lines := append([]string{initLine, notifLine}, requests...)
	stdin := strings.Join(lines, "\n") + "\n"

	args := append([]string{"--db", dbPath, "mcp"}, mcpFlags...)
	var out bytes.Buffer
	if err := cli.Run(ctx, args, strings.NewReader(stdin), &out); err != nil {
		t.Fatalf("cli.Run(%v) failed: %v\nstdout:\n%s", args, err, out.String())
	}

	var resps []mcp.Response
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var resp mcp.Response
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("unmarshal MCP response line: %v (%s)", err, line)
		}
		resps = append(resps, resp)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan MCP output: %v", err)
	}
	if len(resps) < 1+len(requests) {
		t.Fatalf("expected at least %d MCP responses, got %d", 1+len(requests), len(resps))
	}
	return resps[1:] // drop initialize response
}

func runV6ScopedMCPRequests(t *testing.T, ctx context.Context, dbPath, actor, asOf string, requests []string) []mcp.Response {
	t.Helper()
	flags := []string{"--standing-auth", "--actor", actor}
	if asOf != "" {
		flags = append(flags, "--standing-auth-as-of", asOf)
	}
	return runV6MCPRequests(t, ctx, dbPath, flags, requests)
}

func decodeV6MCPOpResult[T any](t *testing.T, resp mcp.Response) (string, T, bool) {
	t.Helper()
	payload, isErr := decodeMCPToolText[struct {
		Operation string `json:"operation"`
		Result    T      `json:"result"`
	}](t, resp)
	return payload.Operation, payload.Result, isErr
}

func v6SnapshotSQLiteState(t *testing.T, ctx context.Context, dbPath string) (string, []byte) {
	t.Helper()
	hRO, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly(%s): %v", dbPath, err)
	}
	state, err := hRO.StateSummary(ctx)
	_ = hRO.Close()
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	raw, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", dbPath, err)
	}
	return state.Digest, raw
}

func v6AssertSQLiteUnchanged(t *testing.T, ctx context.Context, dbPath, wantDigest string, wantBytes []byte, label string) {
	t.Helper()
	gotDigest, gotBytes := v6SnapshotSQLiteState(t, ctx, dbPath)
	if !bytes.Equal(wantBytes, gotBytes) {
		t.Fatalf("%s: SQLite file bytes mutated unexpectedly", label)
	}
	if gotDigest != wantDigest {
		t.Fatalf("%s: HouseholdState.Digest changed from %q to %q", label, wantDigest, gotDigest)
	}
}

func TestAutonomousLifecycleFixture(t *testing.T) {
	ctx := context.Background()

	t.Run("opening_balance_sheet_11_domains_and_8_completeness_domains", func(t *testing.T) {
		fx := seedAutonomousHouseholdFixture(t)
		h := fx.OpenOperator(t, ctx)
		defer func() { _ = h.Close() }()

		// Verify exact $544,400.00 (54,440,000 cents) opening net worth on 2026-01-01
		// via NetWorthBridge (zero-activity 2026-01-01 -> 2026-01-02 window) with $0.00 residual.
		reVals := v6RealEstateMarketValues(t)
		bridge, err := h.NetWorthBridge(ctx, planning.NetWorthBridgeRequest{
			FromDate:                   "2026-01-01",
			ToDate:                     "2026-01-02",
			FromRealEstateMarketValues: reVals,
			ToRealEstateMarketValues:   reVals,
		})
		if err != nil {
			t.Fatalf("NetWorthBridge(opening): %v", err)
		}
		if !bridge.Complete || !bridge.ReconciledToCent {
			t.Fatalf("opening bridge complete=%t reconciled=%t missing=%v", bridge.Complete, bridge.ReconciledToCent, bridge.MissingInputs)
		}
		openNW, ok := bridge.OpeningNetWorth.Value()
		if !ok || openNW.Cents() != v6OpeningNetWorthCents {
			t.Fatalf("openingNetWorth = (%v, %t), want $544,400.00 (54440000 cents)", openNW, ok)
		}
		if bridge.UnexplainedResidual.Cents() != 0 {
			t.Fatalf("opening unexplainedResidual = %s, want $0.00", bridge.UnexplainedResidual)
		}

		// Verify all 8 A2 completeness domains are represented on the seeded household.
		comp, err := h.AssessFinancialCompleteness(ctx, planning.FinancialCompletenessRequest{
			Period: planning.DateRange{From: "2026-01-01", Through: "2026-01-31"},
			AsOf:   "2026-01-31",
		})
		if err != nil {
			t.Fatalf("AssessFinancialCompleteness: %v", err)
		}
		targetsByDomain := make(map[string]int, len(comp.Domains))
		for _, d := range comp.Domains {
			targetsByDomain[d.Domain] = d.TargetCount
		}
		for _, dom := range v6AllCompletenessDomains {
			if targetsByDomain[dom] <= 0 {
				t.Fatalf("A2 completeness domain %q has %d targets, want > 0 (all=%+v)", dom, targetsByDomain[dom], comp.Domains)
			}
		}

		// Exercise Month 1 flow helper + scoped dry-run cycle to verify exact +$8,300.00
		// operating delta ($552,700.00), complete_reconciled across all 8 domains, and $0.00 residual.
		fx.ingestMonthFlows(t, ctx, h, 1, v6MonthFlowOptions{})
		if _, err := h.ReconcileHousehold(ctx, planning.HouseholdReconciliationRequest{
			Period: planning.DateRange{From: "2026-01-01", Through: "2026-01-31"},
			AsOf:   "2026-02-02",
		}); err != nil {
			t.Fatalf("ReconcileHousehold(2026-01): %v", err)
		}
		compM1, err := h.AssessFinancialCompleteness(ctx, planning.FinancialCompletenessRequest{
			Period: planning.DateRange{From: "2026-01-01", Through: "2026-01-31"},
			AsOf:   "2026-02-02",
		})
		if err != nil {
			t.Fatalf("AssessFinancialCompleteness(2026-01): %v", err)
		}
		if compM1.Status != planning.CompletenessStatusCompleteReconciled || !compM1.CloseReady {
			t.Fatalf("Month 1 completeness = %s closeReady=%t findings=%+v", compM1.Status, compM1.CloseReady, compM1.Findings)
		}

		m1Bridge, err := h.NetWorthBridge(ctx, planning.NetWorthBridgeRequest{
			FromDate:                   "2026-01-01",
			ToDate:                     "2026-01-31",
			FromRealEstateMarketValues: reVals,
			ToRealEstateMarketValues:   reVals,
		})
		if err != nil {
			t.Fatalf("NetWorthBridge(2026-01): %v", err)
		}
		m1CloseNW, ok := m1Bridge.ClosingNetWorth.Value()
		wantM1Cents := v6OpeningNetWorthCents + v6MonthlyOperatingDeltaCents
		if !ok || m1CloseNW.Cents() != wantM1Cents {
			t.Fatalf("Month 1 closingNetWorth = (%v, %t), want $552,700.00 (%d cents)", m1CloseNW, ok, wantM1Cents)
		}
		if m1Bridge.MarketReturn.Cents() != 0 || m1Bridge.DebtPrincipalPaydown.Cents() != 1200_00 || m1Bridge.UnexplainedResidual.Cents() != 0 {
			t.Fatalf("Month 1 bridge = (market=%s debt=%s residual=%s), want ($0.00, $1,200.00, $0.00)",
				m1Bridge.MarketReturn, m1Bridge.DebtPrincipalPaydown, m1Bridge.UnexplainedResidual)
		}

		// Exercise Month 2 (flat) and Month 3 (VTI $240 -> $242, +$2,150.00 MTM) to verify
		// the MTM helper math reconciles to exact $0.00 residual as well.
		fx.ingestMonthFlows(t, ctx, h, 2, v6MonthFlowOptions{})
		fx.ingestMonthFlows(t, ctx, h, 3, v6MonthFlowOptions{ApplyMonth3VTIMTM: true})
		if _, err := h.ReconcileHousehold(ctx, planning.HouseholdReconciliationRequest{
			Period: planning.DateRange{From: "2026-02-01", Through: "2026-03-31"},
			AsOf:   "2026-04-02",
		}); err != nil {
			t.Fatalf("ReconcileHousehold(2026-02..03): %v", err)
		}
		m3Bridge, err := h.NetWorthBridge(ctx, planning.NetWorthBridgeRequest{
			FromDate:                   "2026-02-28",
			ToDate:                     "2026-03-31",
			FromRealEstateMarketValues: reVals,
			ToRealEstateMarketValues:   reVals,
		})
		if err != nil {
			t.Fatalf("NetWorthBridge(2026-03 MTM): %v", err)
		}
		m3CloseNW, ok := m3Bridge.ClosingNetWorth.Value()
		wantM3Cents := v6OpeningNetWorthCents + 3*v6MonthlyOperatingDeltaCents + v6Month3VTIMTMDeltaCents
		if !ok || m3CloseNW.Cents() != wantM3Cents {
			t.Fatalf("Month 3 closingNetWorth = (%v, %t), want $571,450.00 (%d cents)", m3CloseNW, ok, wantM3Cents)
		}
		if m3Bridge.MarketReturn.Cents() != v6Month3VTIMTMDeltaCents || m3Bridge.UnexplainedResidual.Cents() != 0 {
			t.Fatalf("Month 3 MTM bridge = (market=%s residual=%s), want ($2,150.00, $0.00)", m3Bridge.MarketReturn, m3Bridge.UnexplainedResidual)
		}
	})

	t.Run("unknown_real_estate_boundary", func(t *testing.T) {
		fx := seedAutonomousHouseholdFixture(t)
		h := fx.OpenOperator(t, ctx)
		defer func() { _ = h.Close() }()

		// Omitting realEstateMarketValues for home-primary must yield closingNetWorth.status == "unknown"
		// with home-primary reported missing — never substituting purchase price ($580,000) or $0.00.
		summary, err := h.MonthlyCloseSummary(ctx, planning.MonthlyCloseSummaryRequest{
			Month: "2026-01",
			AsOf:  "2026-02-02",
		})
		if err != nil {
			t.Fatalf("MonthlyCloseSummary(without realEstateMarketValues): %v", err)
		}
		if _, known := summary.ClosingNetWorth.Value(); known {
			t.Fatalf("expected ClosingNetWorth to be unknown when home-primary market value omitted, got %+v", summary.ClosingNetWorth)
		}
		var wireSummary struct {
			ClosingNetWorth struct {
				Status string `json:"status"`
			} `json:"closingNetWorth"`
		}
		rawSummary, err := json.Marshal(summary)
		if err != nil {
			t.Fatalf("marshal summary: %v", err)
		}
		if err := json.Unmarshal(rawSummary, &wireSummary); err != nil {
			t.Fatalf("unmarshal wire summary: %v", err)
		}
		if wireSummary.ClosingNetWorth.Status != "unknown" {
			t.Fatalf("wire closingNetWorth.status = %q, want unknown", wireSummary.ClosingNetWorth.Status)
		}
		if !slices.Contains(summary.NetWorthBridge.MissingInputs, "missing-real-estate-valuation:property:home-primary") {
			t.Fatalf("NetWorthBridge.MissingInputs = %v, want missing-real-estate-valuation:property:home-primary", summary.NetWorthBridge.MissingInputs)
		}

		// Also confirm MonthlyCloseStatus balance sheet lists real-estate / home-primary as unknown
		// and excludes purchase price ($580,000) from KnownNetWorth.
		status, err := h.MonthlyCloseStatus(ctx, planning.MonthlyCloseStatusRequest{
			Month:            "2026-01",
			AsOf:             "2026-02-02",
			ApplyClosePolicy: true,
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus(without realEstateMarketValues): %v", err)
		}
		if _, known := status.BalanceSheet.NetWorth.Value(); known {
			t.Fatalf("BalanceSheet.NetWorth unexpectedly known without realEstateMarketValues")
		}
		if !slices.Contains(status.BalanceSheet.MissingValuationRefs, "property:home-primary") {
			t.Fatalf("BalanceSheet.MissingValuationRefs = %v, want property:home-primary", status.BalanceSheet.MissingValuationRefs)
		}
		foundMissingRE := false
		for _, acct := range status.BalanceSheet.Accounts {
			if acct.Source == "real-estate" && acct.ID == "home-primary" {
				if _, known := acct.Value.Value(); known || acct.MissingReason != "missing-real-estate-valuation" {
					t.Fatalf("real-estate:home-primary account = %+v, want unknown with missing-real-estate-valuation", acct)
				}
				foundMissingRE = true
			}
		}
		if !foundMissingRE {
			t.Fatalf("real-estate:home-primary not found in BalanceSheet.Accounts: %+v", status.BalanceSheet.Accounts)
		}
		// KnownNetWorth must NOT include the $580,000 purchase price ($544,400 - $600,000 = -$55,600.00).
		if status.BalanceSheet.KnownNetWorth.Cents() != v6OpeningNetWorthCents-v6HomeMarketValueCents {
			t.Fatalf("KnownNetWorth without RE market value = %s, want -$55,600.00 (never purchase price)", status.BalanceSheet.KnownNetWorth)
		}
	})

	t.Run("verify_household_valid_and_nonzero_seeded_collections", func(t *testing.T) {
		fx := seedAutonomousHouseholdFixture(t)

		// Verify via Go API and CLI `ops verify-household`.
		h := fx.OpenOperator(t, ctx)
		ver, err := h.Verify(ctx)
		_ = h.Close()
		if err != nil {
			t.Fatalf("h.Verify: %v", err)
		}
		if !ver.Valid || len(ver.Issues) != 0 {
			t.Fatalf("Verify valid=%t issues=%+v, want valid=true zero issues", ver.Valid, ver.Issues)
		}

		env, cliErr := runV6CLIJSON(t, ctx, fx.DBPath, `{}`, "ops", "verify-household")
		if cliErr != nil || !env.OK {
			t.Fatalf("CLI ops verify-household failed: ok=%t err=%v envErr=%+v", env.OK, cliErr, env.Error)
		}
		var cliVer planning.HouseholdVerification
		if err := json.Unmarshal(env.Result, &cliVer); err != nil {
			t.Fatalf("unmarshal CLI verify-household: %v", err)
		}
		if !cliVer.Valid || len(cliVer.Issues) != 0 {
			t.Fatalf("CLI verify-household valid=%t issues=%+v", cliVer.Valid, cliVer.Issues)
		}

		for _, col := range []string{
			"household_entity",
			"estate_instrument",
			"ownership_edge",
			"insurance_policy",
			"household_mandate",
			"data_source",
			"close_policy",
			"standing_authorization",
			"investment_account",
			"real_estate_property",
			"quote",
			"plan",
		} {
			if cliVer.Records[col] <= 0 {
				t.Fatalf("verify-household collection %q count = %d, want > 0 (records=%+v)", col, cliVer.Records[col], cliVer.Records)
			}
		}
	})

	t.Run("fault_injected_store_wrapper_atomic_rollback", func(t *testing.T) {
		fx := seedAutonomousHouseholdFixture(t)
		beforeDigest, beforeBytes := v6SnapshotSQLiteState(t, ctx, fx.DBPath)

		hFault, faultStore := openV6FaultInjectedSQLiteHousehold(t, ctx, fx.DBPath)
		faultStore.ArmFailOnPut(1)
		if _, err := hFault.SaveMerchantRule(ctx, planning.MerchantRule{
			ID:            "fault-test-rule",
			Destination:   "checking",
			PayeeContains: "Fault Shop",
			Category:      "misc",
		}); !errors.Is(err, v6ErrInjectedStoreFault) {
			t.Fatalf("expected v6ErrInjectedStoreFault on Put fault, got %v", err)
		}
		if faultStore.FaultsTriggered() != 1 {
			t.Fatalf("faultsTriggered = %d, want 1", faultStore.FaultsTriggered())
		}
		v6AssertSQLiteUnchanged(t, ctx, fx.DBPath, beforeDigest, beforeBytes, "Put fault rollback")

		faultStore.ArmFailOnUpdate(1)
		if _, err := hFault.SaveMerchantRule(ctx, planning.MerchantRule{
			ID:            "fault-test-rule-2",
			Destination:   "checking",
			PayeeContains: "Fault Shop 2",
			Category:      "misc",
		}); !errors.Is(err, v6ErrInjectedStoreFault) {
			t.Fatalf("expected v6ErrInjectedStoreFault on Update fault, got %v", err)
		}
		v6AssertSQLiteUnchanged(t, ctx, fx.DBPath, beforeDigest, beforeBytes, "Update fault rollback")

		// Disarming restores normal writes cleanly.
		faultStore.Disarm()
		if _, err := hFault.SaveMerchantRule(ctx, planning.MerchantRule{
			ID:            "post-disarm-rule",
			Destination:   "checking",
			PayeeContains: "Clean Shop",
			Category:      "misc",
		}); err != nil {
			t.Fatalf("SaveMerchantRule after disarm: %v", err)
		}
	})

	t.Run("host_scoped_go_cli_mcp_runners_and_write_fence", func(t *testing.T) {
		fx := seedAutonomousHouseholdFixture(t)
		beforeDigest, beforeBytes := v6SnapshotSQLiteState(t, ctx, fx.DBPath)
		evalInstant := v6MonthCloseInstant(1) // 2026-02-02T05:00:00Z
		evalInstantRFC3339 := evalInstant.Format(time.RFC3339)

		// 1. Host-scoped Go handle: single-sampled clock + read-only dry-run succeeds.
		base, scoped, calls := fx.OpenScopedAgent(t, ctx, evalInstant)
		dryRes, err := scoped.RunAutonomousCycle(ctx, planning.RunAutonomousCycleRequest{
			Month:                  "2026-01",
			DryRun:                 true,
			RealEstateMarketValues: v6RealEstateMarketValues(t),
			StandingAuth:           v6StandingAuthContext("fixture-dryrun-1"),
		})
		_ = base.Close()
		if err != nil {
			t.Fatalf("scoped Go dry-run RunAutonomousCycle: %v", err)
		}
		if calls.Load() != 1 || dryRes.WritesPerformed || dryRes.ResolvedAsOf != "2026-02-02" {
			t.Fatalf("scoped Go dry-run = (calls=%d writes=%t resolved=%s), want (1, false, 2026-02-02)",
				calls.Load(), dryRes.WritesPerformed, dryRes.ResolvedAsOf)
		}
		v6AssertSQLiteUnchanged(t, ctx, fx.DBPath, beforeDigest, beforeBytes, "scoped Go dry-run")

		// 2. Scoped CLI: denies record-sync-coverage (ADR-0007 prohibited_evidence_minting).
		covReq := `{"sourceId":"src-bank-main","domain":"transactions","targetRef":"bank:checking","status":"complete","coveredFrom":"2026-01-01","coveredThrough":"2026-01-31","lastSyncedAt":"2026-01-31T22:00:00Z","effectiveAt":"2026-01-31"}`
		cliEnv, cliErr := runV6ScopedCLIJSON(t, ctx, fx.DBPath, v6AutonomousActorID, evalInstantRFC3339, "record-sync-coverage", covReq)
		if cliErr == nil || cliEnv.OK || cliEnv.Error == nil || cliEnv.Error.Code != "write_not_permitted" {
			t.Fatalf("scoped CLI record-sync-coverage = env:%+v err:%v, want write_not_permitted", cliEnv, cliErr)
		}
		v6AssertSQLiteUnchanged(t, ctx, fx.DBPath, beforeDigest, beforeBytes, "scoped CLI denied record-sync-coverage")

		// 3. Scoped MCP (--standing-auth --actor --standing-auth-as-of):
		//    read op succeeds and prohibited write op fails closed via decodeMCPToolText.
		resps := runV6ScopedMCPRequests(t, ctx, fx.DBPath, v6AutonomousActorID, evalInstantRFC3339, []string{
			v6MCPToolCallRPC(t, 2, "verify-household", map[string]any{}),
			v6MCPToolCallRPC(t, 3, "record-sync-coverage", map[string]any{
				"sourceId":       "src-bank-main",
				"domain":         "transactions",
				"targetRef":      "bank:checking",
				"status":         "complete",
				"coveredFrom":    "2026-01-01",
				"coveredThrough": "2026-01-31",
				"lastSyncedAt":   "2026-01-31T22:00:00Z",
				"effectiveAt":    "2026-01-31",
			}),
		})
		mcpOp, mcpVer, isErr := decodeV6MCPOpResult[planning.HouseholdVerification](t, resps[0])
		if isErr || mcpOp != "verify-household" || !mcpVer.Valid {
			t.Fatalf("scoped MCP verify-household = (op=%q isErr=%t valid=%t)", mcpOp, isErr, mcpVer.Valid)
		}
		mcpDenied, deniedIsErr := decodeMCPToolText[map[string]any](t, resps[1])
		if !deniedIsErr || mcpDenied["code"] != "write_not_permitted" {
			t.Fatalf("scoped MCP record-sync-coverage = (isErr=%t payload=%+v), want write_not_permitted", deniedIsErr, mcpDenied)
		}
		v6AssertSQLiteUnchanged(t, ctx, fx.DBPath, beforeDigest, beforeBytes, "scoped MCP denied record-sync-coverage")
	})

	t.Run("strict_metrics_assertions", func(t *testing.T) {
		m := newAutonomousVerificationMetrics()
		for range 15 {
			m.recordScenarioPass()
		}
		for range 6 {
			m.recordZeroTouchClose(true)
		}
		m.recordUnexplainedVariance(0)
		m.assertStrict(t)

		// Verify strict rejection of every violated metric invariant.
		badCases := []struct {
			name   string
			mutate func(*autonomousVerificationMetrics)
		}{
			{"missing_scenario", func(x *autonomousVerificationMetrics) { x.ScenariosPassed = 14 }},
			{"partial_close_rate", func(x *autonomousVerificationMetrics) { x.ZeroTouchCloseSucceeded = 5; x.recomputeRate() }},
			{"duplicate_activity", func(x *autonomousVerificationMetrics) { x.DuplicateCanonicalActivityCount = 1 }},
			{"unauthorized_mutation", func(x *autonomousVerificationMetrics) { x.UnauthorizedMutationCount = 1 }},
			{"unexplained_variance", func(x *autonomousVerificationMetrics) { x.recordUnexplainedVariance(-1) }},
			{"reproducibility_drop", func(x *autonomousVerificationMetrics) { x.HistoricalReproducibilityBps = 9999 }},
			{"llm_call", func(x *autonomousVerificationMetrics) { x.LLMCalls = 1 }},
			{"network_call", func(x *autonomousVerificationMetrics) { x.ExternalNetworkCalls = 1 }},
		}
		for _, tc := range badCases {
			cp := *m
			tc.mutate(&cp)
			if err := cp.validateStrict(); err == nil {
				t.Fatalf("expected validateStrict to reject %s (%+v)", tc.name, cp)
			}
		}
	})
}
