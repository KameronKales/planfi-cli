package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

// strategyWriteSpyStore wraps a household.Store and counts Update calls so
// tests can prove read-only strategy operations perform zero storage writes
// (INV-0009-06).
type strategyWriteSpyStore struct {
	inner       household.Store
	updateCalls atomic.Int64
}

func (s *strategyWriteSpyStore) View(ctx context.Context, fn func(household.Reader) error) error {
	return s.inner.View(ctx, fn)
}

func (s *strategyWriteSpyStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	s.updateCalls.Add(1)
	return s.inner.Update(ctx, fn)
}

func (s *strategyWriteSpyStore) Close() error {
	return s.inner.Close()
}

func seedExtractCandidateActionsHousehold(t *testing.T, h *Household) {
	t.Helper()
	ctx := t.Context()

	// 1. Entities.
	for _, ent := range []HouseholdEntity{
		{ID: "pat", Kind: HouseholdEntityPerson, DisplayName: "Pat"},
		{ID: "child-maya", Kind: HouseholdEntityPerson, DisplayName: "Maya"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			Payload:     ent,
			EffectiveAt: "2026-01-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
	}

	// 2. Opening cash + scheduled June bills creating a cash_calendar reserve breach.
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(2_500_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	for _, e := range []Entry{
		{ID: "salary", Name: "Salary", Kind: Income, Frequency: Monthly, StartDate: "2026-06-01", Amount: USDFromCents(1_000_000)},
		{ID: "rent", Name: "Rent", Kind: Expense, Frequency: Monthly, StartDate: "2026-06-05", Amount: USDFromCents(400_000)},
		{ID: "est-tax", Name: "Estimated Tax", Kind: Expense, Frequency: Once, StartDate: "2026-06-15", Amount: USDFromCents(2_200_000)},
	} {
		if _, err := h.SaveEntry(ctx, e, ""); err != nil {
			t.Fatalf("SaveEntry(%s): %v", e.ID, err)
		}
	}

	// 3. Active HouseholdMandate with $15,000 cash floor so the $22,000 tax bill triggers a breach.
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdMandate{
			CashReserveFloor:            USDFromCents(1_500_000),
			CashReserveTarget:           USDFromCents(2_000_000),
			MonthlyInvestTarget:         USDFromCents(200_000),
			AllocationTargets:           []MandateAllocationTarget{{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500}, {AssetClass: "bonds", TargetBps: 3000, BandBps: 500}},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{TaxPriorityEmergencyCash, TaxPriorityHighInterestDebt, TaxPriorityHSA},
			AlertMaterialityUSD:         USDFromCents(10_000),
			FamilyPriorities:            []string{"Preserve reserve floor", "Fund education"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	// 4. Saved high-APR lender loans for debt_payoff avalanche extraction.
	aprCard := 0.2199
	minCard := USDFromCents(35_000)
	aprAuto := 0.0650
	minAuto := USDFromCents(45_000)
	for _, loan := range []LenderLoan{
		{
			ID:                "loan-card-1",
			Date:              "2026-01-01",
			Principal:         USDFromCents(1_200_000),
			DefaultAPR:        &aprCard,
			DefaultMinPayment: &minCard,
		},
		{
			ID:                "loan-auto-1",
			Date:              "2026-01-01",
			Principal:         USDFromCents(1_500_000),
			DefaultAPR:        &aprAuto,
			DefaultMinPayment: &minAuto,
		},
	} {
		if _, err := h.SaveLenderLoan(ctx, loan); err != nil {
			t.Fatalf("SaveLenderLoan(%s): %v", loan.ID, err)
		}
	}

	// 5. Taxable brokerage account with unrealized loss lot (TLH) + 529 account for goal feasibility.
	lotBasis := USDFromCents(4_800_000)
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-taxable",
			Name:        "Taxable Brokerage",
			Owners:      []string{"pat"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     KnownBalance(USDFromCents(4_000_000)),
			Holdings: []InvestmentHolding{
				{
					Name:       "Vanguard Total Stock Market ETF",
					Symbol:     "VTI",
					AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
					Value:      USDFromCents(4_000_000),
					CostBasis:  &lotBasis,
					Lot: &BrokerageLot{
						ID:       "lot-vti-1",
						Acquired: "2025-01-10",
						Shares:   200,
					},
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(brok-taxable): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "edu-529-maya",
			Name:        "Maya 529",
			Owners:      []string{"pat"},
			Institution: "Vanguard",
			Kind:        "529",
			AsOf:        "2026-06-15",
			Balance:     KnownBalance(USDFromCents(1_000_000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(edu-529-maya): %v", err)
	}
	quotePrice, err := ParseUnitPrice("200.00")
	if err != nil {
		t.Fatalf("ParseUnitPrice: %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []QuoteObservation{
		{
			Symbol: "VTI",
			Price:  quotePrice,
			AsOf:   time.Date(2026, 6, 15, 16, 0, 0, 0, time.UTC),
			Source: "synthetic-test",
		},
	}); err != nil {
		t.Fatalf("SaveQuotes: %v", err)
	}

	// 6. Active HouseholdGoal with funding shortfall + BaselineFinancialPlan.
	plannedMonthly := USDFromCents(20_000)
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdGoal{
			ID:                "goal-college-maya",
			Name:              "Maya College Tuition",
			Category:          GoalCategoryEducation,
			Priority:          GoalPriorityImportant,
			Status:            GoalStatusActive,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(USDFromCents(5_000_000)),
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2030-06-15",
			OwnerEntityIDs:    []string{"pat"},
			FundingSources: []GoalFundingSource{
				{
					SourceKind:                 GoalFundingSourceInvestmentAccount,
					SourceRef:                  "edu-529-maya",
					AllocationBps:              10000,
					PlannedMonthlyContribution: &plannedMonthly,
				},
			},
			Flexibility: GoalFlexibility{
				AmountFlexibility: GoalAmountFlexibilityFixed,
				TimingFlexibility: GoalTimingFlexibilityFixed,
			},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdGoal: %v", err)
	}

	if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
		EffectiveAt: "2026-06-01",
		Payload:     sampleBaselinePlanPayload("default"),
	}); err != nil {
		t.Fatalf("SaveBaselinePlan: %v", err)
	}
}

func TestExtractCandidateActions(t *testing.T) {
	t.Run("multi_domain_extraction_determinism_and_zero_writes", func(t *testing.T) {
		spy := &strategyWriteSpyStore{inner: memory.New()}
		h, err := WithStore(spy)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		seedExtractCandidateActionsHousehold(t, h)
		ctx := t.Context()

		stateBefore, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatalf("HouseholdState before: %v", err)
		}
		writesBefore := spy.updateCalls.Load()

		req := ExtractCandidateActionsRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-06",
			DebtPayoff: &DebtPayoffBriefInput{
				ExtraMonthlyPayment: USDFromCents(50_000),
				SavedLoans: []SavedDebtPayoffSelection{
					{LoanID: "loan-card-1"},
					{LoanID: "loan-auto-1"},
				},
			},
		}

		res1, err := h.ExtractCandidateActions(ctx, req)
		if err != nil {
			t.Fatalf("ExtractCandidateActions #1: %v", err)
		}
		res2, err := h.ExtractCandidateActions(ctx, req)
		if err != nil {
			t.Fatalf("ExtractCandidateActions #2: %v", err)
		}

		// INV-0009-06: zero storage writes during ExtractCandidateActions.
		if got := spy.updateCalls.Load() - writesBefore; got != 0 {
			t.Fatalf("ExtractCandidateActions invoked store.Update %d times, want 0", got)
		}
		stateAfter, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatalf("HouseholdState after: %v", err)
		}
		if stateAfter.Digest != stateBefore.Digest {
			t.Fatalf("HouseholdState.Digest mutated: before=%s after=%s", stateBefore.Digest, stateAfter.Digest)
		}

		// Valid 64-hex HouseholdState.Digest provenance.
		if res1.HouseholdStateDigest != stateBefore.Digest {
			t.Fatalf("result HouseholdStateDigest = %q, want %q", res1.HouseholdStateDigest, stateBefore.Digest)
		}
		if err := ValidateDocumentSHA256(res1.HouseholdStateDigest); err != nil {
			t.Fatalf("result HouseholdStateDigest is not 64-hex: %v", err)
		}

		// Determinism: repeated extraction must produce byte-identical JSON.
		raw1, err := json.Marshal(res1)
		if err != nil {
			t.Fatalf("marshal res1: %v", err)
		}
		raw2, err := json.Marshal(res2)
		if err != nil {
			t.Fatalf("marshal res2: %v", err)
		}
		if !bytes.Equal(raw1, raw2) {
			t.Fatalf("ExtractCandidateActions is non-deterministic:\nrun1=%s\nrun2=%s", raw1, raw2)
		}
		if strings.Contains(string(raw1), "standingAuthorizationEligible") {
			t.Fatalf("result JSON unexpectedly contains standingAuthorizationEligible: %s", raw1)
		}
		for _, bad := range []string{`"actions":null`, `"sourceSections":null`, `"missingInputs":null`, `"diagnostics":null`} {
			if strings.Contains(string(raw1), bad) {
				t.Fatalf("result JSON marshaled nil slice (%s): %s", bad, raw1)
			}
		}

		// Verify extracted actions span multiple domains and every action validates cleanly.
		var (
			foundReserve bool
			foundDebt    bool
			foundGoal    bool
			foundTLH     bool
		)
		for i, act := range res1.Actions {
			if err := act.Validate(); err != nil {
				t.Fatalf("action[%d] (%s) failed Validate: %v", i, act.ID, err)
			}
			if i > 0 && res1.Actions[i-1].ID >= act.ID {
				t.Fatalf("actions not strictly sorted by ID: %q >= %q", res1.Actions[i-1].ID, act.ID)
			}
			if act.Provenance.HouseholdStateDigest != stateBefore.Digest {
				t.Fatalf("action %s digest = %q, want %q", act.ID, act.Provenance.HouseholdStateDigest, stateBefore.Digest)
			}
			switch {
			case act.SourceOp == "budget-calendar" && act.Kind == "reserve_replenishment":
				foundReserve = true
				if len(act.ResourceEffects) != 1 || act.ResourceEffects[0].ResourceRef != StrategyResourceHouseholdCash || act.ResourceEffects[0].Amount.Cents() <= 0 {
					t.Fatalf("expected positive household-cash debit on reserve action, got %+v", act.ResourceEffects)
				}
			case act.SourceOp == "compare-debt-payoff" && act.Kind == "debt_extra_payment":
				foundDebt = true
				if len(act.ResourceEffects) != 1 || act.ResourceEffects[0].ResourceRef != StrategyResourceMonthlySavingsCapacity || act.ResourceEffects[0].Amount.Cents() != 50_000 {
					t.Fatalf("expected $500.00 monthly-savings-capacity debit on debt action, got %+v", act.ResourceEffects)
				}
				if nw, ok := act.ExpectedNetWorthDelta.Value(); !ok || nw.Cents() <= 0 {
					t.Fatalf("expected positive interest savings in ExpectedNetWorthDelta, got %+v", act.ExpectedNetWorthDelta)
				}
			case act.SourceOp == "evaluate-goal-feasibility":
				foundGoal = true
				if len(act.GoalIDs) != 1 || act.GoalIDs[0] != "goal-college-maya" {
					t.Fatalf("expected goalIds [goal-college-maya], got %v", act.GoalIDs)
				}
				if len(act.ResourceEffects) != 1 || act.ResourceEffects[0].Amount.Cents() <= 0 {
					t.Fatalf("expected engine-computed funding resourceEffect on goal action, got %+v", act.ResourceEffects)
				}
			case act.SourceOp == "screen-tax-loss-harvesting" && act.Kind == "tax_loss_harvest":
				foundTLH = true
				if act.TaxEffects == nil || act.TaxEffects.TaxYear != 2026 {
					t.Fatalf("expected 2026 taxEffects on TLH action, got %+v", act.TaxEffects)
				}
			}
		}
		if !foundReserve || !foundDebt || !foundGoal || !foundTLH {
			t.Fatalf("expected multi-domain actions (reserve=%v debt=%v goal=%v tlh=%v); got %d actions: %+v",
				foundReserve, foundDebt, foundGoal, foundTLH, len(res1.Actions), res1.Actions)
		}
	})

	t.Run("sqlite_read_only_snapshot_and_empty_household", func(t *testing.T) {
		requireSQLite(t)
		h, err := Open(t.Context(), filepath.Join(t.TempDir(), "strategy-extract.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		ctx := t.Context()
		res, err := h.ExtractCandidateActions(ctx, ExtractCandidateActionsRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatalf("empty household ExtractCandidateActions: %v", err)
		}
		if len(res.Actions) != 0 {
			t.Fatalf("expected 0 actions on empty household, got %d", len(res.Actions))
		}
		if err := ValidateDocumentSHA256(res.HouseholdStateDigest); err != nil {
			t.Fatalf("invalid digest on empty household: %v", err)
		}
		if res.Completeness != StrategyCompletenessPartial {
			t.Fatalf("expected partial completeness on empty household, got %q", res.Completeness)
		}
	})

	t.Run("invalid_requests_return_rfc6901_pointers", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		ctx := t.Context()
		_, err = h.ExtractCandidateActions(ctx, ExtractCandidateActionsRequest{AsOf: "2026-02-30"})
		assertStrategyInvalidPointer(t, err, "/asOf")

		_, err = h.ExtractCandidateActions(ctx, ExtractCandidateActionsRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-05",
		})
		assertStrategyInvalidPointer(t, err, "/cashHorizonThroughMonth")

		_, err = h.ExtractCandidateActions(ctx, ExtractCandidateActionsRequest{
			AsOf:           "2026-06-15",
			BaselinePlanID: "plan-a",
			GoalFeasibility: &GoalFeasibilityBriefInput{
				PlanID: "plan-b",
			},
		})
		assertStrategyInvalidPointer(t, err, "/baselinePlanId")
	})
}
