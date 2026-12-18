package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func openMandateHydrationHousehold(t *testing.T, backend string) (*planning.Household, household.Store) {
	t.Helper()
	if backend == "memory" {
		store := memory.New()
		h, err := planning.WithStore(store)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h, store
	}
	requireSQLite(t)
	h, err := planning.Open(t.Context(), filepath.Join(t.TempDir(), "mandate-hydration.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h, nil
}

func testHydrationMandate(floorCents, targetCents int64, alloc []planning.MandateAllocationTarget) planning.HouseholdMandate {
	return planning.HouseholdMandate{
		CashReserveFloor:            planning.USDFromCents(floorCents),
		CashReserveTarget:           planning.USDFromCents(targetCents),
		MonthlyInvestTarget:         planning.USDFromCents(250000),
		AllocationTargets:           alloc,
		MaxSingleStockBps:           1500,
		MinUmbrellaCoverageRatioBps: 10000,
		TaxPriorityOrder: []string{
			planning.TaxPriorityEmergencyCash,
			planning.TaxPriority401kMatch,
			planning.TaxPriorityTaxableBrokerage,
		},
		AlertMaterialityUSD: planning.USDFromCents(50000),
		FamilyPriorities:    []string{"Maintain operating liquidity"},
	}
}

func assertInvalidPointerAndMessage(t *testing.T, err error, wantPtr, wantMsg string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %s, got nil", wantPtr)
	}
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	ptr, ok := contractjson.Pointer(err)
	if !ok || ptr != wantPtr {
		t.Fatalf("pointer=%q ok=%v, want %q (err=%v)", ptr, ok, wantPtr, err)
	}
	if wantMsg != "" && !strings.Contains(err.Error(), wantMsg) {
		t.Fatalf("error %q missing expected substring %q", err.Error(), wantMsg)
	}
}

func injectFutureMandateSchemaRow(t *testing.T, ctx context.Context, store household.Store) {
	t.Helper()
	futureEnv := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{}}`
	recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(ctx, func(tx household.Writer) error {
		return tx.Put(storage.K("householdmandate", planning.HouseholdMandateDefaultID), recBytes)
	}); err != nil {
		t.Fatal(err)
	}
}

func setupMandateSweepFixture(t *testing.T, ctx context.Context, h *planning.Household) {
	t.Helper()
	if _, err := h.SetOpeningCash(ctx, "2025-01-01", planning.USDFromCents(6000000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "utilities",
		Name:      "Utilities",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2025-01-15",
		Amount:    planning.USDFromCents(50000),
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReconcileMonth(ctx, "2025-01", planning.USDFromCents(5950000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "broker",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Custodian",
			Kind:        "brokerage",
			AsOf:        "2025-01-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(1000000)),
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMandateSweepReviewHydration(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, _ := openMandateHydrationHousehold(t, backend)
			setupMandateSweepFixture(t, ctx, h)

			share50 := 5000
			floor50k := planning.USDFromCents(5000000)
			floorZero := planning.USDFromCents(0)
			floorNeg := planning.USDFromCents(-100)

			// Mode 1: No active mandate.
			_, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:       "2025-01",
				ThroughDate: "2025-02-28",
				AccountID:   "broker",
				ShareBps:    &share50,
			})
			assertInvalidPointerAndMessage(t, err, "/reserveFloor", "supply a nonnegative unassigned cash reserve")

			// Explicit $50,000 floor: limiting cash $59,000 - $50,000 = $9,000 surplus -> 50% = $4,500 transfer.
			noMandate50k, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:        "2025-01",
				ThroughDate:  "2025-02-28",
				AccountID:    "broker",
				ReserveFloor: &floor50k,
				ShareBps:     &share50,
			})
			if err != nil {
				t.Fatalf("no-mandate explicit 50k failed: %v", err)
			}
			if noMandate50k.MandateApplied != nil {
				t.Fatalf("expected nil MandateApplied without mandate, got %+v", noMandate50k.MandateApplied)
			}
			if noMandate50k.Breakdown == nil || noMandate50k.Breakdown.ReserveFloor.Cents() != 5000000 || noMandate50k.Breakdown.ProposedTransfer.Cents() != 450000 {
				t.Fatalf("unexpected no-mandate 50k breakdown: %+v", noMandate50k.Breakdown)
			}
			noMandate50kJSON, err := json.Marshal(noMandate50k)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(noMandate50kJSON, []byte(`"mandateApplied"`)) {
				t.Fatalf("expected mandateApplied omitted from JSON, got %s", noMandate50kJSON)
			}

			// Explicit $0.00 floor: limiting cash $59,000 - $0 = $59,000 surplus -> 50% = $29,500 transfer.
			noMandateZero, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:        "2025-01",
				ThroughDate:  "2025-02-28",
				AccountID:    "broker",
				ReserveFloor: &floorZero,
				ShareBps:     &share50,
			})
			if err != nil {
				t.Fatalf("no-mandate explicit $0.00 failed: %v", err)
			}
			if noMandateZero.Breakdown == nil || noMandateZero.Breakdown.ReserveFloor.Cents() != 0 || noMandateZero.Breakdown.ProposedTransfer.Cents() != 2950000 {
				t.Fatalf("unexpected no-mandate $0.00 breakdown: %+v", noMandateZero.Breakdown)
			}
			noMandateZeroJSON, err := json.Marshal(noMandateZero)
			if err != nil {
				t.Fatal(err)
			}

			// Mode 2: Active mandate with omitted reserveFloor.
			alloc := []planning.MandateAllocationTarget{
				{AssetClass: "bonds", TargetBps: 4000, BandBps: 500},
				{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
			}
			env1, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:     testHydrationMandate(4500000, 5000000, alloc),
				EffectiveAt: "2025-01-01",
			})
			if err != nil {
				t.Fatal(err)
			}

			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			// Hydrated $45,000 floor: $59,000 - $45,000 = $14,000 surplus -> 50% = $7,000 transfer.
			hydrated1, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:       "2025-01",
				ThroughDate: "2025-02-28",
				AccountID:   "broker",
				ShareBps:    &share50,
			})
			if err != nil {
				t.Fatalf("hydrated sweep review rev 1 failed: %v", err)
			}
			if hydrated1.Breakdown == nil || hydrated1.Breakdown.ReserveFloor.Cents() != 4500000 || hydrated1.Breakdown.Surplus.Cents() != 1400000 || hydrated1.Breakdown.ProposedTransfer.Cents() != 700000 {
				t.Fatalf("unexpected hydrated rev 1 breakdown: %+v", hydrated1.Breakdown)
			}
			if hydrated1.Quote == nil || hydrated1.Quote.ReserveFloor.Cents() != 4500000 || hydrated1.Quote.ProposedTransfer.Cents() != 700000 {
				t.Fatalf("unexpected hydrated rev 1 quote: %+v", hydrated1.Quote)
			}
			if hydrated1.MandateApplied == nil {
				t.Fatal("expected MandateApplied when reserveFloor hydrated from mandate")
			}
			if err := hydrated1.MandateApplied.Validate(); err != nil {
				t.Fatalf("invalid MandateApplied: %v", err)
			}
			if hydrated1.MandateApplied.Revision != env1.Revision ||
				hydrated1.MandateApplied.EffectiveAt != "2025-01-01" ||
				!slices.Equal(hydrated1.MandateApplied.HydratedFields, []string{"reserveFloor"}) {
				t.Fatalf("unexpected MandateApplied rev 1: %+v", hydrated1.MandateApplied)
			}

			// Update mandate to rev 2 ($47,000 floor -> $12,000 surplus -> $6,000 transfer).
			env2, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:          testHydrationMandate(4700000, 5200000, alloc),
				EffectiveAt:      "2025-02-01",
				ExpectedRevision: env1.Revision,
			})
			if err != nil {
				t.Fatal(err)
			}
			hydrated2, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:       "2025-01",
				ThroughDate: "2025-02-28",
				AccountID:   "broker",
				ShareBps:    &share50,
			})
			if err != nil {
				t.Fatalf("hydrated sweep review rev 2 failed: %v", err)
			}
			if hydrated2.Breakdown == nil || hydrated2.Breakdown.ReserveFloor.Cents() != 4700000 || hydrated2.Breakdown.ProposedTransfer.Cents() != 600000 {
				t.Fatalf("unexpected hydrated rev 2 breakdown: %+v", hydrated2.Breakdown)
			}
			if hydrated2.MandateApplied == nil || hydrated2.MandateApplied.Revision != env2.Revision || hydrated2.MandateApplied.EffectiveAt != "2025-02-01" {
				t.Fatalf("unexpected MandateApplied rev 2: %+v", hydrated2.MandateApplied)
			}

			// Negative explicit reserveFloor still fails at /reserveFloor even with an active mandate.
			_, err = h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:        "2025-01",
				ThroughDate:  "2025-02-28",
				AccountID:    "broker",
				ReserveFloor: &floorNeg,
				ShareBps:     &share50,
			})
			assertInvalidPointerAndMessage(t, err, "/reserveFloor", "supply a nonnegative unassigned cash reserve")

			// Mode 3: Active mandate with explicit overrides ($50k, $0.00, and equal-to-mandate $47k).
			override50k, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:        "2025-01",
				ThroughDate:  "2025-02-28",
				AccountID:    "broker",
				ReserveFloor: &floor50k,
				ShareBps:     &share50,
			})
			if err != nil {
				t.Fatalf("explicit 50k override with active mandate failed: %v", err)
			}
			override50kJSON, err := json.Marshal(override50k)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(override50kJSON, noMandate50kJSON) {
				t.Fatalf("explicit 50k override drifted from no-mandate baseline:\ngot:  %s\nwant: %s", override50kJSON, noMandate50kJSON)
			}

			overrideZero, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:        "2025-01",
				ThroughDate:  "2025-02-28",
				AccountID:    "broker",
				ReserveFloor: &floorZero,
				ShareBps:     &share50,
			})
			if err != nil {
				t.Fatalf("explicit $0.00 override with active mandate failed: %v", err)
			}
			overrideZeroJSON, err := json.Marshal(overrideZero)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(overrideZeroJSON, noMandateZeroJSON) {
				t.Fatalf("explicit $0.00 override drifted from no-mandate baseline:\ngot:  %s\nwant: %s", overrideZeroJSON, noMandateZeroJSON)
			}

			floor47k := planning.USDFromCents(4700000)
			overrideSame, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:        "2025-01",
				ThroughDate:  "2025-02-28",
				AccountID:    "broker",
				ReserveFloor: &floor47k,
				ShareBps:     &share50,
			})
			if err != nil {
				t.Fatalf("explicit same-as-mandate override failed: %v", err)
			}
			if overrideSame.MandateApplied != nil {
				t.Fatalf("explicit reserveFloor matching mandate value must still omit MandateApplied, got %+v", overrideSame.MandateApplied)
			}

			// Verify read-only calls after rev 2 left household digest untouched.
			stateAfterRev2, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if stateBefore.Digest == stateAfterRev2.Digest {
				t.Fatal("expected rev 2 write to advance household state digest")
			}
			stateAfterReads, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if stateAfterRev2.Digest != stateAfterReads.Digest {
				t.Fatal("MonthEndSweepReview mutated household state")
			}

			// Archived (tombstoned) mandate behaves like no active mandate.
			if _, err := h.ArchiveHouseholdMandate(ctx, planning.ArchiveHouseholdMandateRequest{
				EffectiveAt:      "2025-03-01",
				ExpectedRevision: env2.Revision,
			}); err != nil {
				t.Fatal(err)
			}
			_, err = h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:       "2025-01",
				ThroughDate: "2025-02-28",
				AccountID:   "broker",
				ShareBps:    &share50,
			})
			assertInvalidPointerAndMessage(t, err, "/reserveFloor", "supply a nonnegative unassigned cash reserve")

			afterArchive50k, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
				Month:        "2025-01",
				ThroughDate:  "2025-02-28",
				AccountID:    "broker",
				ReserveFloor: &floor50k,
				ShareBps:     &share50,
			})
			if err != nil {
				t.Fatal(err)
			}
			afterArchive50kJSON, err := json.Marshal(afterArchive50k)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(afterArchive50kJSON, noMandate50kJSON) {
				t.Fatalf("post-archive explicit 50k drifted from no-mandate baseline:\ngot:  %s\nwant: %s", afterArchive50kJSON, noMandate50kJSON)
			}
		})
	}

	t.Run("future_schema_version_fails_closed_on_hydration_only", func(t *testing.T) {
		ctx := t.Context()
		h, store := openMandateHydrationHousehold(t, "memory")
		setupMandateSweepFixture(t, ctx, h)
		injectFutureMandateSchemaRow(t, ctx, store)

		share50 := 5000
		floorZero := planning.USDFromCents(0)

		// Omitted reserveFloor reads mandate and fails closed.
		_, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
			Month:       "2025-01",
			ThroughDate: "2025-02-28",
			AccountID:   "broker",
			ShareBps:    &share50,
		})
		if !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("expected ErrUnsupportedSchemaVersion when hydrating future mandate, got %v", err)
		}

		// Explicit reserveFloor ($0.00) does not read mandate -> zero mandate leakage.
		res, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
			Month:        "2025-01",
			ThroughDate:  "2025-02-28",
			AccountID:    "broker",
			ReserveFloor: &floorZero,
			ShareBps:     &share50,
		})
		if err != nil {
			t.Fatalf("explicit $0.00 reserveFloor must not fail on future mandate schema: %v", err)
		}
		if res.MandateApplied != nil || res.Breakdown == nil || res.Breakdown.ProposedTransfer.Cents() != 2950000 {
			t.Fatalf("unexpected explicit override result: %+v", res)
		}
	})
}

func setupMandateRebalanceFixture(t *testing.T, ctx context.Context, h *planning.Household) {
	t.Helper()
	// $100,000 IRA: 63% US equity ($63,000), 37% bonds ($37,000) -> exact +/-3% drift vs 60/40 target.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "ira-main",
			Name:        "Main Traditional IRA",
			Owners:      []string{"Alex"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2026-01-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(10000000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "US Index", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(6300000)},
				{Name: "Bond Index", Symbol: "BND", AssetClass: "bonds", Value: planning.USDFromCents(3700000)},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func assertRebalanceTradeTotals(t *testing.T, res planning.InventoryRebalanceResult, wantTradeCount int, wantSellCents int64) {
	t.Helper()
	if res.Proposal == nil {
		t.Fatalf("expected non-nil proposal, missing=%v", res.Missing)
	}
	if len(res.Proposal.Trades) != wantTradeCount {
		t.Fatalf("got %d trades (%+v), want %d", len(res.Proposal.Trades), res.Proposal.Trades, wantTradeCount)
	}
	if wantTradeCount == 0 {
		for _, alloc := range res.Proposal.Allocation {
			if alloc.BeyondBand {
				t.Fatalf("expected all allocations within band, got %+v", res.Proposal.Allocation)
			}
		}
		return
	}
	var sellCents, buyCents int64
	for _, tr := range res.Proposal.Trades {
		switch tr.Action {
		case "sell":
			if tr.AssetClass != "us_equity" || tr.AccountID != "ira-main" {
				t.Fatalf("unexpected sell trade: %+v", tr)
			}
			sellCents += tr.Amount.Cents()
		case "buy":
			if tr.AssetClass != "bonds" || tr.AccountID != "ira-main" {
				t.Fatalf("unexpected buy trade: %+v", tr)
			}
			buyCents += tr.Amount.Cents()
		}
	}
	if sellCents != wantSellCents || buyCents != wantSellCents {
		t.Fatalf("got sell=%d buy=%d cents, want %d", sellCents, buyCents, wantSellCents)
	}
}

func hasHeterogeneousBandAssumption(assumptions []string) bool {
	for _, note := range assumptions {
		if strings.Contains(note, "strictest band") && strings.Contains(note, "HouseholdMandate") {
			return true
		}
	}
	return false
}

func TestMandateRebalanceHydration(t *testing.T) {
	targets6040 := []planning.RebalancingTargets{
		{AssetClass: "bonds", TargetPct: 0.4},
		{AssetClass: "us_equity", TargetPct: 0.6},
	}
	bandZero := 0.0
	bandFive := 0.05

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, _ := openMandateHydrationHousehold(t, backend)
			setupMandateRebalanceFixture(t, ctx, h)

			// Mode 1: No active mandate.
			_, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
			})
			assertInvalidPointerAndMessage(t, err, "/targets", "target fractions must sum to one")

			_, err = h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
				RebalanceBandPct:      &bandZero,
			})
			assertInvalidPointerAndMessage(t, err, "/targets", "target fractions must sum to one")

			// Explicit 60/40 targets, omitted band -> specialist default 5% band -> 3% drift within band -> 0 trades.
			noMandateDefault, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				Targets:               targets6040,
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
			})
			if err != nil {
				t.Fatalf("no-mandate default band failed: %v", err)
			}
			if noMandateDefault.MandateApplied != nil {
				t.Fatalf("expected nil MandateApplied without mandate, got %+v", noMandateDefault.MandateApplied)
			}
			assertRebalanceTradeTotals(t, noMandateDefault, 0, 0)
			noMandateDefaultJSON, err := json.Marshal(noMandateDefault)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(noMandateDefaultJSON, []byte(`"mandateApplied"`)) {
				t.Fatalf("expected mandateApplied omitted from JSON, got %s", noMandateDefaultJSON)
			}

			// Explicit 60/40 targets + explicit 0.0 band -> 3% drift exceeds 0% -> $3,000 sell/buy.
			noMandateZero, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				Targets:               targets6040,
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
				RebalanceBandPct:      &bandZero,
			})
			if err != nil {
				t.Fatalf("no-mandate 0.0 band failed: %v", err)
			}
			if noMandateZero.MandateApplied != nil {
				t.Fatalf("expected nil MandateApplied, got %+v", noMandateZero.MandateApplied)
			}
			assertRebalanceTradeTotals(t, noMandateZero, 2, 300000)
			noMandateZeroJSON, err := json.Marshal(noMandateZero)
			if err != nil {
				t.Fatal(err)
			}

			// Mode 2: Active mandate with uniform bandBps (500 bps = 5%).
			uniformAlloc := []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 4000, BandBps: 500},
			}
			env1, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:     testHydrationMandate(2500000, 3000000, uniformAlloc),
				EffectiveAt: "2026-01-01",
			})
			if err != nil {
				t.Fatal(err)
			}

			// Both targets and rebalanceBandPct omitted -> hydrates 60/40 + 5% band -> 0 trades, no heterogeneous note.
			hydratedUniform, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
			})
			if err != nil {
				t.Fatalf("hydrated uniform mandate failed: %v", err)
			}
			assertRebalanceTradeTotals(t, hydratedUniform, 0, 0)
			if hydratedUniform.MandateApplied == nil {
				t.Fatal("expected MandateApplied for uniform hydration")
			}
			if err := hydratedUniform.MandateApplied.Validate(); err != nil {
				t.Fatalf("invalid MandateApplied: %v", err)
			}
			if hydratedUniform.MandateApplied.Revision != env1.Revision ||
				hydratedUniform.MandateApplied.EffectiveAt != "2026-01-01" ||
				!slices.Equal(hydratedUniform.MandateApplied.HydratedFields, []string{"rebalanceBandPct", "targets"}) {
				t.Fatalf("unexpected uniform MandateApplied: %+v", hydratedUniform.MandateApplied)
			}
			if hasHeterogeneousBandAssumption(hydratedUniform.Proposal.Assumptions) {
				t.Fatalf("did not expect heterogeneous band assumption for uniform bandBps, got %+v", hydratedUniform.Proposal.Assumptions)
			}

			// Omitted targets + explicit 0.0 rebalanceBandPct overrides uniform 500 bps mandate!
			hydratedTargetsZeroBand, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
				RebalanceBandPct:      &bandZero,
			})
			if err != nil {
				t.Fatalf("hydrated targets + explicit 0.0 band failed: %v", err)
			}
			assertRebalanceTradeTotals(t, hydratedTargetsZeroBand, 2, 300000)
			if hydratedTargetsZeroBand.MandateApplied == nil ||
				!slices.Equal(hydratedTargetsZeroBand.MandateApplied.HydratedFields, []string{"targets"}) {
				t.Fatalf("expected only targets hydrated, got %+v", hydratedTargetsZeroBand.MandateApplied)
			}
			if hasHeterogeneousBandAssumption(hydratedTargetsZeroBand.Proposal.Assumptions) {
				t.Fatalf("did not expect heterogeneous band note when band was explicit: %+v", hydratedTargetsZeroBand.Proposal.Assumptions)
			}

			// Mode 3: Active mandate with heterogeneous bandBps (us_equity: 500 bps, bonds: 200 bps).
			// Strictest min(bandBps) = 200 bps = 2.00% -> 3% drift exceeds 2% band -> $3,000 sell/buy + assumption note!
			heteroAlloc := []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 4000, BandBps: 200},
			}
			env2, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:          testHydrationMandate(2500000, 3000000, heteroAlloc),
				EffectiveAt:      "2026-01-15",
				ExpectedRevision: env1.Revision,
			})
			if err != nil {
				t.Fatal(err)
			}

			stateBeforeReads, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			hydratedHetero, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
			})
			if err != nil {
				t.Fatalf("hydrated heterogeneous mandate failed: %v", err)
			}
			assertRebalanceTradeTotals(t, hydratedHetero, 2, 300000)
			if hydratedHetero.MandateApplied == nil ||
				hydratedHetero.MandateApplied.Revision != env2.Revision ||
				hydratedHetero.MandateApplied.EffectiveAt != "2026-01-15" ||
				!slices.Equal(hydratedHetero.MandateApplied.HydratedFields, []string{"rebalanceBandPct", "targets"}) {
				t.Fatalf("unexpected heterogeneous MandateApplied: %+v", hydratedHetero.MandateApplied)
			}
			if !hasHeterogeneousBandAssumption(hydratedHetero.Proposal.Assumptions) {
				t.Fatalf("expected heterogeneous band assumption note, got %+v", hydratedHetero.Proposal.Assumptions)
			}
			var foundExactNote bool
			for _, note := range hydratedHetero.Proposal.Assumptions {
				if strings.Contains(note, "200 bps") && strings.Contains(note, "500 bps") && strings.Contains(note, "2.00%") {
					foundExactNote = true
				}
			}
			if !foundExactNote {
				t.Fatalf("heterogeneous band note missing exact bounds (200..500 bps / 2.00%%): %+v", hydratedHetero.Proposal.Assumptions)
			}

			// Explicit custom targets (50/50 -> $13,000 drift) + omitted band hydrates strictest 200 bps band.
			explicitTargetsHydratedBand, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs: []string{"ira-main"},
				Targets: []planning.RebalancingTargets{
					{AssetClass: "us_equity", TargetPct: 0.5},
					{AssetClass: "bonds", TargetPct: 0.5},
				},
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
			})
			if err != nil {
				t.Fatalf("explicit targets + hydrated band failed: %v", err)
			}
			assertRebalanceTradeTotals(t, explicitTargetsHydratedBand, 2, 1300000)
			if explicitTargetsHydratedBand.MandateApplied == nil ||
				!slices.Equal(explicitTargetsHydratedBand.MandateApplied.HydratedFields, []string{"rebalanceBandPct"}) {
				t.Fatalf("expected only rebalanceBandPct hydrated, got %+v", explicitTargetsHydratedBand.MandateApplied)
			}
			if !hasHeterogeneousBandAssumption(explicitTargetsHydratedBand.Proposal.Assumptions) {
				t.Fatalf("expected heterogeneous band assumption note when band hydrated, got %+v", explicitTargetsHydratedBand.Proposal.Assumptions)
			}

			// Omitted targets + explicit 0.05 band overrides strictest 200 bps -> 0 trades and NO heterogeneous note.
			hydratedTargetsExplicitFive, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
				RebalanceBandPct:      &bandFive,
			})
			if err != nil {
				t.Fatalf("hydrated targets + explicit 0.05 band failed: %v", err)
			}
			assertRebalanceTradeTotals(t, hydratedTargetsExplicitFive, 0, 0)
			if hydratedTargetsExplicitFive.MandateApplied == nil ||
				!slices.Equal(hydratedTargetsExplicitFive.MandateApplied.HydratedFields, []string{"targets"}) {
				t.Fatalf("expected only targets hydrated, got %+v", hydratedTargetsExplicitFive.MandateApplied)
			}
			if hasHeterogeneousBandAssumption(hydratedTargetsExplicitFive.Proposal.Assumptions) {
				t.Fatalf("must not append heterogeneous band note when rebalanceBandPct is explicit: %+v", hydratedTargetsExplicitFive.Proposal.Assumptions)
			}

			// Full explicit override (explicit targets + explicit 0.0 band) matches no-mandate baseline byte-for-byte.
			fullOverrideZero, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				Targets:               targets6040,
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
				RebalanceBandPct:      &bandZero,
			})
			if err != nil {
				t.Fatalf("full explicit override failed: %v", err)
			}
			fullOverrideZeroJSON, err := json.Marshal(fullOverrideZero)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(fullOverrideZeroJSON, noMandateZeroJSON) {
				t.Fatalf("full explicit override drifted from no-mandate baseline:\ngot:  %s\nwant: %s", fullOverrideZeroJSON, noMandateZeroJSON)
			}

			// Explicit empty Targets slice ([]RebalancingTargets{}) is NOT treated as omitted.
			_, err = h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				Targets:               []planning.RebalancingTargets{},
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
			})
			assertInvalidPointerAndMessage(t, err, "/targets", "target fractions must sum to one")

			// Verify read-only calls did not mutate household state.
			stateAfterReads, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if stateBeforeReads.Digest != stateAfterReads.Digest {
				t.Fatal("RebalanceWithAccounts mutated household state")
			}

			// Missing-data account (Proposal == nil) still populates MandateApplied cleanly without panicking.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "ira-incomplete",
					Name:        "Incomplete IRA",
					Owners:      []string{"Alex"},
					Institution: "Example Custodian",
					Kind:        "traditional-ira",
					AsOf:        "2026-01-31",
					Balance:     planning.KnownBalance(planning.USDFromCents(500000)),
					Holdings: []planning.InvestmentHolding{
						{Name: "Unclassified Fund", Value: planning.USDFromCents(500000)},
					},
				},
			}); err != nil {
				t.Fatal(err)
			}
			missingRes, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-incomplete"},
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
			})
			if err != nil {
				t.Fatalf("missing-data hydrated rebalance failed: %v", err)
			}
			if missingRes.Proposal != nil || len(missingRes.Missing) == 0 || missingRes.MandateApplied == nil {
				t.Fatalf("expected Missing diagnostic + MandateApplied with nil Proposal, got %+v", missingRes)
			}

			// Archived (tombstoned) mandate restores no-mandate behavior completely.
			if _, err := h.ArchiveHouseholdMandate(ctx, planning.ArchiveHouseholdMandateRequest{
				EffectiveAt:      "2026-02-01",
				ExpectedRevision: env2.Revision,
			}); err != nil {
				t.Fatal(err)
			}
			_, err = h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
			})
			assertInvalidPointerAndMessage(t, err, "/targets", "target fractions must sum to one")

			afterArchiveDefault, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
				AccountIDs:            []string{"ira-main"},
				Targets:               targets6040,
				FilingStatus:          "single",
				OrdinaryTaxableIncome: planning.USDFromCents(10000000),
			})
			if err != nil {
				t.Fatal(err)
			}
			afterArchiveDefaultJSON, err := json.Marshal(afterArchiveDefault)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(afterArchiveDefaultJSON, noMandateDefaultJSON) {
				t.Fatalf("post-archive default band drifted from no-mandate baseline:\ngot:  %s\nwant: %s", afterArchiveDefaultJSON, noMandateDefaultJSON)
			}
		})
	}

	t.Run("future_schema_version_fails_closed_on_hydration_only", func(t *testing.T) {
		ctx := t.Context()
		h, store := openMandateHydrationHousehold(t, "memory")
		setupMandateRebalanceFixture(t, ctx, h)
		injectFutureMandateSchemaRow(t, ctx, store)

		// Omitted targets reads mandate and fails closed.
		_, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
			AccountIDs:            []string{"ira-main"},
			FilingStatus:          "single",
			OrdinaryTaxableIncome: planning.USDFromCents(10000000),
		})
		if !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("expected ErrUnsupportedSchemaVersion when hydrating targets from future mandate, got %v", err)
		}

		// Explicit targets + omitted band reads mandate and fails closed.
		_, err = h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
			AccountIDs:            []string{"ira-main"},
			Targets:               targets6040,
			FilingStatus:          "single",
			OrdinaryTaxableIncome: planning.USDFromCents(10000000),
		})
		if !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("expected ErrUnsupportedSchemaVersion when hydrating rebalanceBandPct from future mandate, got %v", err)
		}

		// Both targets and rebalanceBandPct explicit -> zero mandate leakage.
		res, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
			AccountIDs:            []string{"ira-main"},
			Targets:               targets6040,
			FilingStatus:          "single",
			OrdinaryTaxableIncome: planning.USDFromCents(10000000),
			RebalanceBandPct:      &bandZero,
		})
		if err != nil {
			t.Fatalf("full explicit override must not fail on future mandate schema: %v", err)
		}
		if res.MandateApplied != nil {
			t.Fatalf("expected nil MandateApplied, got %+v", res.MandateApplied)
		}
		assertRebalanceTradeTotals(t, res, 2, 300000)
	})
}
