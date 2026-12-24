package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

func mandateEvalBasePayload() HouseholdMandate {
	return HouseholdMandate{
		CashReserveFloor:    USDFromCents(2_000_000), // $20,000.00
		CashReserveTarget:   USDFromCents(3_000_000), // $30,000.00
		MonthlyInvestTarget: USDFromCents(250_000),   // $2,500.00
		AllocationTargets: []MandateAllocationTarget{
			{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
			{AssetClass: "intl_equity", TargetBps: 2000, BandBps: 500},
			{AssetClass: "bonds", TargetBps: 2000, BandBps: 500},
		},
		MaxSingleStockBps:           1000,
		MinUmbrellaCoverageRatioBps: 15000, // 1.50x
		TaxPriorityOrder: []string{
			TaxPriorityEmergencyCash,
			TaxPriority401kMatch,
			TaxPriorityHSA,
			TaxPriorityRothIRA,
		},
		AlertMaterialityUSD: USDFromCents(50_000), // $500.00
		FamilyPriorities:    []string{"Protect liquid runway", "Maintain target allocation"},
	}
}

func findMandateRule(t *testing.T, res EvaluateMandateResult, ruleID string) MandateRuleEvaluation {
	t.Helper()
	wantOrder := mandateCanonicalRuleOrder()
	if len(res.Rules) != MandateRuleCount {
		t.Fatalf("len(Rules) = %d, want %d", len(res.Rules), MandateRuleCount)
	}
	for i, wantID := range wantOrder {
		if res.Rules[i].RuleID != wantID {
			t.Fatalf("Rules[%d].RuleID = %q, want canonical %q", i, res.Rules[i].RuleID, wantID)
		}
		if res.Rules[i].Diagnostics == nil {
			t.Fatalf("Rules[%d] (%s) has nil Diagnostics, want non-nil []", i, res.Rules[i].RuleID)
		}
	}
	for _, r := range res.Rules {
		if r.RuleID == ruleID {
			return r
		}
	}
	t.Fatalf("rule %q not found in result", ruleID)
	return MandateRuleEvaluation{}
}

func assertKnownBalanceCents(t *testing.T, label string, got Balance, wantCents int64) {
	t.Helper()
	v, ok := got.Value()
	if !ok {
		t.Fatalf("%s = unknown, want %s", label, USDFromCents(wantCents).String())
	}
	if v.Cents() != wantCents {
		t.Fatalf("%s = %s (%d¢), want %s (%d¢)", label, v.String(), v.Cents(), USDFromCents(wantCents).String(), wantCents)
	}
}

func assertMandateUnknownBalance(t *testing.T, label string, got Balance) {
	t.Helper()
	if v, ok := got.Value(); ok {
		t.Fatalf("%s = %s, want unknown Balance{}", label, v.String())
	}
}

func hasMandateDiagCode(diags []MandateRuleDiagnostic, code string) bool {
	return slices.ContainsFunc(diags, func(d MandateRuleDiagnostic) bool {
		return d.Code == code
	})
}

func mustSaveMandateForEval(t *testing.T, h *Household, m HouseholdMandate, effectiveAt string, expectedRev Revision) VersionedEnvelope[HouseholdMandate] {
	t.Helper()
	env, err := h.SaveHouseholdMandate(t.Context(), SaveHouseholdMandateRequest{
		Payload:          m,
		EffectiveAt:      effectiveAt,
		ExpectedRevision: expectedRev,
	})
	if err != nil {
		t.Fatalf("SaveHouseholdMandate(%s): %v", effectiveAt, err)
	}
	return env
}

func mustSaveMandateUmbrellaPolicy(t *testing.T, h *Household, id string, coverageCents int64, employerSponsored bool) {
	t.Helper()
	if _, err := h.SaveInsurancePolicy(t.Context(), SaveInsurancePolicyRequest{
		Payload: InsurancePolicy{
			ID:                id,
			Kind:              InsurancePolicyUmbrella,
			Carrier:           "Beacon Mutual",
			PolicyNumber:      "UMB-" + id,
			EmployerSponsored: employerSponsored,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			CoverageAmount:    USDFromCents(coverageCents),
			Deductible:        USDFromCents(0),
			AnnualPremium:     USDFromCents(60_000),
			RenewalDate:       "2026-01-01",
		},
		EffectiveAt: "2026-01-01",
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy(%s): %v", id, err)
	}
}

func TestEvaluateMandateCashReserveBoundaries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("M-1a M-1b M-1c exact-cent floor breach, materiality, target warn, and pass", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		m := mandateEvalBasePayload()
		m.MonthlyInvestTarget = USDFromCents(0)
		m.MinUmbrellaCoverageRatioBps = 0
		mustSaveMandateForEval(t, h, m, "2026-01-01", "")

		// Seed volatile brokerage account + credit card bank posting: neither may count as liquid cash!
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "taxable",
				Name:        "Taxable",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Stock", Symbol: "VTI", Value: USDFromCents(6_000_000), AssetClass: "us_equity"},
					{Name: "Intl Stock", Symbol: "VXUS", Value: USDFromCents(2_000_000), AssetClass: "intl_equity"},
					{Name: "Bonds", Symbol: "BND", Value: USDFromCents(2_000_000), AssetClass: "bonds"},
				},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}

		// M-1a via stored opening cash: $19,999.99 -> breach, variance=-$0.01, secondary=-$10,000.01, material=false.
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(1_999_999), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		res1a, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                      "2026-06-15",
			ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(M-1a): %v", err)
		}
		r1a := findMandateRule(t, res1a, MandateRuleCashReserve)
		if r1a.Status != MandateStatusBreach || r1a.Material {
			t.Fatalf("M-1a status=%q material=%v, want breach/false", r1a.Status, r1a.Material)
		}
		assertKnownBalanceCents(t, "M-1a observedUsd", r1a.ObservedUSD, 1_999_999)
		assertKnownBalanceCents(t, "M-1a targetUsd", r1a.TargetUSD, 2_000_000)
		assertKnownBalanceCents(t, "M-1a varianceUsd", r1a.VarianceUSD, -1)
		if r1a.SecondaryVarianceUSD == nil {
			t.Fatalf("M-1a expected non-nil secondaryVarianceUsd")
		}
		assertKnownBalanceCents(t, "M-1a secondaryVarianceUsd", *r1a.SecondaryVarianceUSD, -1_000_001)
		if res1a.OverallStatus != MandateStatusBreach || !res1a.Complete || res1a.Summary.BreachCount != 1 || res1a.Summary.MaterialBreachCount != 0 {
			t.Fatalf("M-1a summary/overall mismatch: overall=%q complete=%v summary=%+v", res1a.OverallStatus, res1a.Complete, res1a.Summary)
		}

		// M-1b: $19,500.00 -> breach/material=true vs $19,500.01 -> breach/material=false.
		for _, tc := range []struct {
			name      string
			cashCents int64
			wantVar   int64
			wantSec   int64
			wantMat   bool
		}{
			{"M-1b $19,500.00 exact materiality boundary", 1_950_000, -50_000, -1_050_000, true},
			{"M-1b $19,500.01 one cent below materiality", 1_950_001, -49_999, -1_049_999, false},
		} {
			res, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
				AsOf:                      "2026-06-15",
				LiquidCashOverrideUSD:     mandateUSDPtr(tc.cashCents),
				ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
			})
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			r := findMandateRule(t, res, MandateRuleCashReserve)
			if r.Status != MandateStatusBreach || r.Material != tc.wantMat {
				t.Fatalf("%s: status=%q material=%v, want breach/%v", tc.name, r.Status, r.Material, tc.wantMat)
			}
			assertKnownBalanceCents(t, tc.name+" varianceUsd", r.VarianceUSD, tc.wantVar)
			if r.SecondaryVarianceUSD == nil {
				t.Fatalf("%s: expected secondaryVarianceUsd", tc.name)
			}
			assertKnownBalanceCents(t, tc.name+" secondaryVarianceUsd", *r.SecondaryVarianceUSD, tc.wantSec)
		}

		// M-1c: $20,000.00 -> warn/material=true; $29,999.99 -> warn/material=false; $30,000.00 -> pass/material=false.
		for _, tc := range []struct {
			name       string
			cashCents  int64
			wantStatus string
			wantVar    int64
			wantMat    bool
		}{
			{"M-1c $20,000.00 at floor", 2_000_000, MandateStatusWarn, -1_000_000, true},
			{"M-1c $29,999.99 one cent below target", 2_999_999, MandateStatusWarn, -1, false},
			{"M-1c $30,000.00 exact target", 3_000_000, MandateStatusPass, 0, false},
			{"M-1c $35,000.00 surplus", 3_500_000, MandateStatusPass, 500_000, false},
		} {
			res, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
				AsOf:                      "2026-06-15",
				LiquidCashOverrideUSD:     mandateUSDPtr(tc.cashCents),
				ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
			})
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			r := findMandateRule(t, res, MandateRuleCashReserve)
			if r.Status != tc.wantStatus || r.Material != tc.wantMat {
				t.Fatalf("%s: status=%q material=%v, want %q/%v", tc.name, r.Status, r.Material, tc.wantStatus, tc.wantMat)
			}
			assertKnownBalanceCents(t, tc.name+" observedUsd", r.ObservedUSD, tc.cashCents)
			assertKnownBalanceCents(t, tc.name+" targetUsd", r.TargetUSD, 3_000_000)
			assertKnownBalanceCents(t, tc.name+" varianceUsd", r.VarianceUSD, tc.wantVar)
			if r.SecondaryVarianceUSD != nil {
				t.Fatalf("%s: unexpected secondaryVarianceUsd on %s: %+v", tc.name, tc.wantStatus, *r.SecondaryVarianceUSD)
			}
		}
	})

	t.Run("M-1d missing liquid deposit cash produces incomplete with unknown Balance and missing_liquid_cash", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		m := mandateEvalBasePayload()
		m.MonthlyInvestTarget = USDFromCents(0)
		m.MinUmbrellaCoverageRatioBps = 0
		mustSaveMandateForEval(t, h, m, "2026-01-01", "")

		// Volatile brokerage alone must NOT fabricate $0.00 or substitute for deposit cash.
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "brokerage-only",
				Name:        "Brokerage Only",
				Owners:      []string{"Alex"},
				Institution: "Fidelity",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Stock", Symbol: "VTI", Value: USDFromCents(6_000_000), AssetClass: "us_equity"},
					{Name: "Intl Stock", Symbol: "VXUS", Value: USDFromCents(2_000_000), AssetClass: "intl_equity"},
					{Name: "Bonds", Symbol: "BND", Value: USDFromCents(2_000_000), AssetClass: "bonds"},
				},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}

		res, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                      "2026-06-15",
			ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(M-1d): %v", err)
		}
		r := findMandateRule(t, res, MandateRuleCashReserve)
		if r.Status != MandateStatusIncomplete || r.Material {
			t.Fatalf("M-1d status=%q material=%v, want incomplete/false", r.Status, r.Material)
		}
		assertMandateUnknownBalance(t, "M-1d observedUsd", r.ObservedUSD)
		assertMandateUnknownBalance(t, "M-1d targetUsd", r.TargetUSD)
		assertMandateUnknownBalance(t, "M-1d varianceUsd", r.VarianceUSD)
		if !hasMandateDiagCode(r.Diagnostics, "missing_liquid_cash") {
			t.Fatalf("M-1d expected missing_liquid_cash diagnostic, got %+v", r.Diagnostics)
		}
		if res.OverallStatus != MandateStatusIncomplete || res.Complete || res.Summary.IncompleteCount != 1 {
			t.Fatalf("M-1d overall=%q complete=%v summary=%+v", res.OverallStatus, res.Complete, res.Summary)
		}
	})
}

func TestEvaluateMandateMonthlyInvestTargetBoundaries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	m := mandateEvalBasePayload()
	m.MinUmbrellaCoverageRatioBps = 0
	mustSaveMandateForEval(t, h, m, "2026-01-01", "")

	// Two brokerage accounts so we can record external inflows, internal cash transfers,
	// and in-kind lot transfers.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-a",
			Name:        "Brokerage A",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-01",
			Balance:     KnownBalance(USDFromCents(10_000_000)),
			Holdings: []InvestmentHolding{
				{Name: "US Stock", Symbol: "VTI", Value: USDFromCents(6_000_000), AssetClass: "us_equity"},
				{Name: "Intl Stock", Symbol: "VXUS", Value: USDFromCents(2_000_000), AssetClass: "intl_equity"},
				{Name: "Bonds", Symbol: "BND", Value: USDFromCents(2_000_000), AssetClass: "bonds"},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-a): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "acct-b",
			Name:        "Brokerage B",
			Owners:      []string{"Alex"},
			Institution: "Fidelity",
			Kind:        "brokerage",
			AsOf:        "2026-06-01",
			Balance:     KnownBalance(USDFromCents(0)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-b): %v", err)
	}

	// M-2a flows in 2026-06:
	// - +$1,500.00 external inflow on 2026-06-05
	// - $10,000.00 internal transfer on 2026-06-10 (excluded)
	// - $5,000.00 in-kind flow on 2026-06-12 (excluded)
	// - +$999.99 external inflow on 2026-06-20
	for _, flow := range []InvestmentFlow{
		{ID: "ext-1", Date: "2026-06-05", ToAccount: "acct-a", Amount: USDFromCents(150_000)},
		{ID: "int-1", Date: "2026-06-10", FromAccount: "acct-a", ToAccount: "acct-b", Amount: USDFromCents(1_000_000)},
		{ID: "ext-2", Date: "2026-06-20", ToAccount: "acct-a", Amount: USDFromCents(99_999)},
	} {
		if _, err := h.SaveInvestmentFlow(ctx, flow); err != nil {
			t.Fatalf("SaveInvestmentFlow(%s): %v", flow.ID, err)
		}
	}
	// Persist an in-kind flow directly via writeInvestmentFlow to exercise exact Kind=="in-kind" exclusion.
	if err := h.db.Update(ctx, func(tx household.Writer) error {
		return writeInvestmentFlow(tx, InvestmentFlow{
			ID:        "inkind-1",
			Kind:      "in-kind",
			Date:      "2026-06-12",
			ToAccount: "acct-b",
			Amount:    USDFromCents(500_000),
		})
	}); err != nil {
		t.Fatalf("writeInvestmentFlow(inkind-1): %v", err)
	}

	// M-2a at asOf=2026-06-15 (mid-month): $1,500.00 - $2,500.00 = -$1,000.00 -> warn, material=true.
	resMid, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
		AsOf:                      "2026-06-15",
		LiquidCashOverrideUSD:     mandateUSDPtr(3_000_000),
		ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
	})
	if err != nil {
		t.Fatalf("EvaluateMandate(M-2a mid-month): %v", err)
	}
	rMid := findMandateRule(t, resMid, MandateRuleMonthlyInvestTarget)
	if rMid.Status != MandateStatusWarn || !rMid.Material {
		t.Fatalf("M-2a (06-15) status=%q material=%v, want warn/true", rMid.Status, rMid.Material)
	}
	assertKnownBalanceCents(t, "M-2a (06-15) observedUsd", rMid.ObservedUSD, 150_000)
	assertKnownBalanceCents(t, "M-2a (06-15) targetUsd", rMid.TargetUSD, 250_000)
	assertKnownBalanceCents(t, "M-2a (06-15) varianceUsd", rMid.VarianceUSD, -100_000)

	// M-2a at asOf=2026-06-30 (month ended): $2,499.99 - $2,500.00 = -$0.01 -> breach, material=false.
	resEnd, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
		AsOf:                      "2026-06-30",
		LiquidCashOverrideUSD:     mandateUSDPtr(3_000_000),
		ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
	})
	if err != nil {
		t.Fatalf("EvaluateMandate(M-2a month-end): %v", err)
	}
	rEnd := findMandateRule(t, resEnd, MandateRuleMonthlyInvestTarget)
	if rEnd.Status != MandateStatusBreach || rEnd.Material {
		t.Fatalf("M-2a (06-30) status=%q material=%v, want breach/false", rEnd.Status, rEnd.Material)
	}
	assertKnownBalanceCents(t, "M-2a (06-30) observedUsd", rEnd.ObservedUSD, 249_999)
	assertKnownBalanceCents(t, "M-2a (06-30) varianceUsd", rEnd.VarianceUSD, -1)

	// M-2b: add +$0.01 external flow on 2026-06-30 -> pass, variance=$0.00, material=false.
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID:        "ext-3",
		Date:      "2026-06-30",
		ToAccount: "acct-a",
		Amount:    USDFromCents(1),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(ext-3): %v", err)
	}
	resPass, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
		AsOf:                      "2026-06-30",
		LiquidCashOverrideUSD:     mandateUSDPtr(3_000_000),
		ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
	})
	if err != nil {
		t.Fatalf("EvaluateMandate(M-2b): %v", err)
	}
	rPass := findMandateRule(t, resPass, MandateRuleMonthlyInvestTarget)
	if rPass.Status != MandateStatusPass || rPass.Material {
		t.Fatalf("M-2b status=%q material=%v, want pass/false", rPass.Status, rPass.Material)
	}
	assertKnownBalanceCents(t, "M-2b observedUsd", rPass.ObservedUSD, 250_000)
	assertKnownBalanceCents(t, "M-2b varianceUsd", rPass.VarianceUSD, 0)

	// External outflow reduces net contributions; explicit prior closed Month="2026-05" on AsOf="2026-06-15" breaches.
	if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
		ID:          "out-may",
		Date:        "2026-05-10",
		FromAccount: "acct-a",
		Amount:      USDFromCents(50_000),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(out-may): %v", err)
	}
	resPrior, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
		AsOf:                      "2026-06-15",
		Month:                     "2026-05",
		LiquidCashOverrideUSD:     mandateUSDPtr(3_000_000),
		ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
	})
	if err != nil {
		t.Fatalf("EvaluateMandate(prior month): %v", err)
	}
	if resPrior.Month != "2026-05" {
		t.Fatalf("Month = %q, want 2026-05", resPrior.Month)
	}
	rPrior := findMandateRule(t, resPrior, MandateRuleMonthlyInvestTarget)
	if rPrior.Status != MandateStatusBreach || !rPrior.Material {
		t.Fatalf("prior month status=%q material=%v, want breach/true", rPrior.Status, rPrior.Material)
	}
	assertKnownBalanceCents(t, "prior month observedUsd", rPrior.ObservedUSD, -50_000)
	assertKnownBalanceCents(t, "prior month varianceUsd", rPrior.VarianceUSD, -300_000)

	// Target == $0.00 -> not_applicable.
	mZero := m
	mZero.MonthlyInvestTarget = USDFromCents(0)
	mustSaveMandateForEval(t, h, mZero, "2026-07-01", "1")
	resNA, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
		AsOf:                      "2026-07-15",
		LiquidCashOverrideUSD:     mandateUSDPtr(3_000_000),
		ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
	})
	if err != nil {
		t.Fatalf("EvaluateMandate(target=0): %v", err)
	}
	rNA := findMandateRule(t, resNA, MandateRuleMonthlyInvestTarget)
	if rNA.Status != MandateStatusNotApplicable || rNA.Material {
		t.Fatalf("target=0 status=%q material=%v, want not_applicable/false", rNA.Status, rNA.Material)
	}
	assertKnownBalanceCents(t, "target=0 varianceUsd", rNA.VarianceUSD, 0)
}

func TestEvaluateMandateAllocationTargetsBoundariesAndCompleteness(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	newAllocMandate := func() HouseholdMandate {
		m := mandateEvalBasePayload()
		m.MonthlyInvestTarget = USDFromCents(0)
		m.MinUmbrellaCoverageRatioBps = 0
		m.AlertMaterialityUSD = USDFromCents(100_000) // $1,000.00
		return m
	}

	t.Run("M-3a exact band boundary ($65,000.00 warn vs $65,000.01 breach)", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()
		mustSaveMandateForEval(t, h, newAllocMandate(), "2026-01-01", "")

		// $65,000.00 us_equity / $100,000.00 -> warn, variance=+$5,000.00, material=true.
		accRev1, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "port-1",
				Name:        "Portfolio",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Stock", Symbol: "VTI", Value: USDFromCents(6_500_000), AssetClass: "us_equity"},
					{Name: "Intl Stock", Symbol: "VXUS", Value: USDFromCents(1_750_000), AssetClass: "intl_equity"},
					{Name: "Bonds", Symbol: "BND", Value: USDFromCents(1_750_000), AssetClass: "bonds"},
				},
			},
		})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount(warn): %v", err)
		}

		resWarn, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                      "2026-06-15",
			LiquidCashOverrideUSD:     mandateUSDPtr(3_000_000),
			ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(M-3a warn): %v", err)
		}
		rWarn := findMandateRule(t, resWarn, MandateRuleAllocationTargets)
		if rWarn.Status != MandateStatusWarn || !rWarn.Material || rWarn.SubjectRef != "us_equity" {
			t.Fatalf("M-3a warn mismatch: status=%q material=%v subjectRef=%q", rWarn.Status, rWarn.Material, rWarn.SubjectRef)
		}
		assertKnownBalanceCents(t, "M-3a warn varianceUsd", rWarn.VarianceUSD, 500_000)
		assertIntPtr(t, "M-3a warn observedBps", rWarn.ObservedBps, 6500)
		assertIntPtr(t, "M-3a warn targetBps", rWarn.TargetBps, 6000)
		assertIntPtr(t, "M-3a warn varianceBps", rWarn.VarianceBps, 500)
		if len(rWarn.AllocationDetails) != 3 ||
			rWarn.AllocationDetails[0].AssetClass != "bonds" ||
			rWarn.AllocationDetails[1].AssetClass != "intl_equity" ||
			rWarn.AllocationDetails[2].AssetClass != "us_equity" {
			t.Fatalf("M-3a AllocationDetails not sorted: %+v", rWarn.AllocationDetails)
		}

		// $65,000.01 us_equity / $100,000.00 -> breach, variance=+$5,000.01, material=true.
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Revision: accRev1.Revision,
			Account: InvestmentAccount{
				ID:          "port-1",
				Name:        "Portfolio",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-16",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Stock", Symbol: "VTI", Value: USDFromCents(6_500_001), AssetClass: "us_equity"},
					{Name: "Intl Stock", Symbol: "VXUS", Value: USDFromCents(1_749_999), AssetClass: "intl_equity"},
					{Name: "Bonds", Symbol: "BND", Value: USDFromCents(1_750_000), AssetClass: "bonds"},
				},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount(breach): %v", err)
		}

		resBreach, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                      "2026-06-16",
			LiquidCashOverrideUSD:     mandateUSDPtr(3_000_000),
			ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(M-3a breach): %v", err)
		}
		rBreach := findMandateRule(t, resBreach, MandateRuleAllocationTargets)
		if rBreach.Status != MandateStatusBreach || !rBreach.Material || rBreach.SubjectRef != "us_equity" {
			t.Fatalf("M-3a breach mismatch: status=%q material=%v subjectRef=%q", rBreach.Status, rBreach.Material, rBreach.SubjectRef)
		}
		assertKnownBalanceCents(t, "M-3a breach varianceUsd", rBreach.VarianceUSD, 500_001)
		assertIntPtr(t, "M-3a breach observedBps", rBreach.ObservedBps, 6500)
	})

	t.Run("M-3b 80% warning boundary ($63,999.99 pass)", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()
		mustSaveMandateForEval(t, h, newAllocMandate(), "2026-01-01", "")

		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "port-3b",
				Name:        "Portfolio",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Stock", Symbol: "VTI", Value: USDFromCents(6_399_999), AssetClass: "us_equity"},
					{Name: "Intl Stock", Symbol: "VXUS", Value: USDFromCents(1_800_001), AssetClass: "intl_equity"},
					{Name: "Bonds", Symbol: "BND", Value: USDFromCents(1_800_000), AssetClass: "bonds"},
				},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}

		res, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                      "2026-06-15",
			LiquidCashOverrideUSD:     mandateUSDPtr(3_000_000),
			ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(M-3b): %v", err)
		}
		r := findMandateRule(t, res, MandateRuleAllocationTargets)
		if r.Status != MandateStatusPass || r.Material {
			t.Fatalf("M-3b status=%q material=%v, want pass/false", r.Status, r.Material)
		}
		assertKnownBalanceCents(t, "M-3b varianceUsd", r.VarianceUSD, 399_999)
	})

	t.Run("M-3c unmandated asset class (other=$200 breach, material=false)", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()
		mustSaveMandateForEval(t, h, newAllocMandate(), "2026-01-01", "")

		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "port-3c",
				Name:        "Portfolio",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Stock", Symbol: "VTI", Value: USDFromCents(6_000_000), AssetClass: "us_equity"},
					{Name: "Intl Stock", Symbol: "VXUS", Value: USDFromCents(1_990_000), AssetClass: "intl_equity"},
					{Name: "Bonds", Symbol: "BND", Value: USDFromCents(1_990_000), AssetClass: "bonds"},
					{Name: "Gold ETF", Symbol: "GLD", Value: USDFromCents(20_000), AssetClass: "other"},
				},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}

		res, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                      "2026-06-15",
			LiquidCashOverrideUSD:     mandateUSDPtr(3_000_000),
			ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND", "GLD"},
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(M-3c): %v", err)
		}
		r := findMandateRule(t, res, MandateRuleAllocationTargets)
		if r.Status != MandateStatusBreach || r.Material || r.SubjectRef != "other" {
			t.Fatalf("M-3c mismatch: status=%q material=%v subjectRef=%q", r.Status, r.Material, r.SubjectRef)
		}
		assertKnownBalanceCents(t, "M-3c observedUsd", r.ObservedUSD, 20_000)
		assertKnownBalanceCents(t, "M-3c targetUsd", r.TargetUSD, 0)
		assertKnownBalanceCents(t, "M-3c varianceUsd", r.VarianceUSD, 20_000)
		assertIntPtr(t, "M-3c observedBps", r.ObservedBps, 20)
		assertIntPtr(t, "M-3c targetBps", r.TargetBps, 0)
		assertIntPtr(t, "M-3c varianceBps", r.VarianceBps, 20)
	})

	t.Run("completeness gaps, accountIds filtering, unknown/duplicate accountIds, and zero portfolio", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()
		mustSaveMandateForEval(t, h, newAllocMandate(), "2026-01-01", "")

		// 0 active accounts -> not_applicable.
		resEmpty, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                  "2026-06-15",
			LiquidCashOverrideUSD: mandateUSDPtr(3_000_000),
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(empty): %v", err)
		}
		rEmpty := findMandateRule(t, resEmpty, MandateRuleAllocationTargets)
		if rEmpty.Status != MandateStatusNotApplicable || rEmpty.Material {
			t.Fatalf("empty portfolio status=%q material=%v, want not_applicable/false", rEmpty.Status, rEmpty.Material)
		}
		assertKnownBalanceCents(t, "empty portfolio varianceUsd", rEmpty.VarianceUSD, 0)

		// Add clean account + unitemized account + partial account + missing balance + missing assetClass.
		accounts := []InvestmentAccount{
			{
				ID:          "clean",
				Name:        "Clean Account",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Stock", Symbol: "VTI", Value: USDFromCents(6_000_000), AssetClass: "us_equity"},
					{Name: "Intl Stock", Symbol: "VXUS", Value: USDFromCents(2_000_000), AssetClass: "intl_equity"},
					{Name: "Bonds", Symbol: "BND", Value: USDFromCents(2_000_000), AssetClass: "bonds"},
				},
			},
			{
				ID:          "unitemized",
				Name:        "Unitemized Account",
				Owners:      []string{"Alex"},
				Institution: "Fidelity",
				Kind:        "401k",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(5_000_000)),
			},
			{
				ID:          "partial",
				Name:        "Partial Account",
				Owners:      []string{"Alex"},
				Institution: "Schwab",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(5_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Stock", Symbol: "VTI", Value: USDFromCents(3_000_000), AssetClass: "us_equity"},
				},
			},
			{
				ID:          "missing-bal",
				Name:        "Missing Balance Account",
				Owners:      []string{"Alex"},
				Institution: "E*TRADE",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
			},
			{
				ID:          "missing-class",
				Name:        "Missing Asset Class Account",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "ira", // fixed below
			},
		}
		accounts[4].Kind = "traditional-ira"
		accounts[4].AsOf = "2026-06-15"
		accounts[4].Balance = KnownBalance(USDFromCents(1_000_000))
		accounts[4].Holdings = []InvestmentHolding{
			{Name: "Unclassified Fund", Symbol: "FUNDX", Value: USDFromCents(1_000_000)},
		}

		for _, a := range accounts {
			if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: a}); err != nil {
				t.Fatalf("SaveInvestmentAccount(%s): %v", a.ID, err)
			}
		}

		// Unfiltered: all 3 diagnostic codes present, status=incomplete, unknown balances, nil AllocationDetails.
		resAll, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                  "2026-06-15",
			LiquidCashOverrideUSD: mandateUSDPtr(3_000_000),
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(incomplete alloc): %v", err)
		}
		rAll := findMandateRule(t, resAll, MandateRuleAllocationTargets)
		if rAll.Status != MandateStatusIncomplete || rAll.Material || len(rAll.AllocationDetails) != 0 {
			t.Fatalf("incomplete alloc mismatch: status=%q material=%v details=%d", rAll.Status, rAll.Material, len(rAll.AllocationDetails))
		}
		assertMandateUnknownBalance(t, "incomplete alloc observedUsd", rAll.ObservedUSD)
		assertMandateUnknownBalance(t, "incomplete alloc targetUsd", rAll.TargetUSD)
		assertMandateUnknownBalance(t, "incomplete alloc varianceUsd", rAll.VarianceUSD)
		for _, wantCode := range []string{"missing_balance", "unitemized_investment_accounts", "missing_asset_class"} {
			if !hasMandateDiagCode(rAll.Diagnostics, wantCode) {
				t.Fatalf("expected diagnostic %q, got %+v", wantCode, rAll.Diagnostics)
			}
		}

		// Filtered to AccountIDs: ["clean"] -> passes cleanly!
		resClean, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                  "2026-06-15",
			AccountIDs:            []string{"clean"},
			LiquidCashOverrideUSD: mandateUSDPtr(3_000_000),
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(clean filter): %v", err)
		}
		rClean := findMandateRule(t, resClean, MandateRuleAllocationTargets)
		if rClean.Status != MandateStatusPass || rClean.Material || len(rClean.AllocationDetails) != 3 {
			t.Fatalf("clean filter mismatch: status=%q material=%v details=%d", rClean.Status, rClean.Material, len(rClean.AllocationDetails))
		}

		// Unknown accountId returns ErrNotFound at /accountIds/1.
		_, err = h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:       "2026-06-15",
			AccountIDs: []string{"clean", "ghost-account"},
		})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown accountId err = %v, want ErrNotFound", err)
		}
		if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/accountIds/1" {
			t.Fatalf("unknown accountId pointer = %q (ok=%v), want /accountIds/1", ptr, ok)
		}

		// Duplicate accountId returns ErrInvalidInput at /accountIds/1.
		_, err = h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:       "2026-06-15",
			AccountIDs: []string{"clean", "clean"},
		})
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("duplicate accountId err = %v, want ErrInvalidInput", err)
		}
		if ptr, ok := contractjson.Pointer(err); !ok || ptr != "/accountIds/1" {
			t.Fatalf("duplicate accountId pointer = %q (ok=%v), want /accountIds/1", ptr, ok)
		}
	})
}

func TestEvaluateMandateMaxSingleStockBoundaries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("M-4a cap 1000 bps with settled-RSU anti-double-count ($10,000 warn, $10,010 breach non-mat, $10,500 breach mat, $7,990 pass)", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			acmeCents  int64
			wantStatus string
			wantMat    bool
			wantObsBps int
			wantVarBps int
			wantVarUSD int64
		}{
			{"$10,000.00 at cap (1000 bps)", 1_000_000, MandateStatusWarn, true, 1000, 0, 0},
			{"$10,010.00 breach non-material (1001 bps)", 1_001_000, MandateStatusBreach, false, 1001, 1, 1_000},
			{"$10,500.00 breach material (1050 bps)", 1_050_000, MandateStatusBreach, true, 1050, 50, 50_000},
			{"$8,000.00 exact 80% warn (800 bps)", 800_000, MandateStatusWarn, true, 800, -200, -200_000},
			{"$7,990.00 below 80% pass (799 bps)", 799_000, MandateStatusPass, false, 799, -201, -201_000},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h, err := WithStore(memory.New())
				if err != nil {
					t.Fatalf("WithStore: %v", err)
				}
				defer h.Close()

				m := mandateEvalBasePayload()
				m.MonthlyInvestTarget = USDFromCents(0)
				m.MinUmbrellaCoverageRatioBps = 0
				m.MaxSingleStockBps = 1000
				m.AlertMaterialityUSD = USDFromCents(50_000) // $500.00
				mustSaveMandateForEval(t, h, m, "2026-01-01", "")

				vtiCents := 10_000_000 - tc.acmeCents
				if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
					Account: InvestmentAccount{
						ID:          "brok-4a",
						Name:        "Brokerage",
						Owners:      []string{"Alex"},
						Institution: "Fidelity",
						Kind:        "brokerage",
						AsOf:        "2026-06-15",
						Balance:     KnownBalance(USDFromCents(10_000_000)),
						Holdings: []InvestmentHolding{
							{Name: "Acme Corp", Symbol: "ACME", Value: USDFromCents(tc.acmeCents), AssetClass: "us_equity"},
							{Name: "Total Stock", Symbol: "VTI", Value: USDFromCents(vtiCents), AssetClass: "us_equity"},
						},
					},
				}); err != nil {
					t.Fatalf("SaveInvestmentAccount: %v", err)
				}

				// Settled RSU grant (vestDate <= asOf) must NOT double-count ACME shares already in brokerage!
				if _, err := h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
					Grant: EquityGrant{
						ID:          "acme-settled-rsu",
						Kind:        "rsu",
						Symbol:      "ACME",
						Owner:       "Alex",
						Employer:    "Acme Corp",
						GrantDate:   "2024-06-01",
						TotalShares: WholeShares(100),
						VestingSchedule: []EquityVestTranche{
							{ID: "tr-settled", VestDate: "2026-06-01", Shares: WholeShares(100)},
						},
					},
				}); err != nil {
					t.Fatalf("SaveEquityGrant: %v", err)
				}

				res, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
					AsOf:                      "2026-06-15",
					LiquidCashOverrideUSD:     mandateUSDPtr(3_000_000),
					ExcludeDiversifiedSymbols: []string{"VTI"},
					SymbolPrices: map[string]UnitPrice{
						"ACME": mustUnitPrice(t, "100.00"),
					},
				})
				if err != nil {
					t.Fatalf("EvaluateMandate(M-4a %s): %v", tc.name, err)
				}
				r := findMandateRule(t, res, MandateRuleMaxSingleStock)
				if r.Status != tc.wantStatus || r.Material != tc.wantMat || r.SubjectRef != "ACME" {
					t.Fatalf("M-4a %s mismatch: status=%q (want %q) material=%v (want %v) subject=%q",
						tc.name, r.Status, tc.wantStatus, r.Material, tc.wantMat, r.SubjectRef)
				}
				assertKnownBalanceCents(t, "observedUsd", r.ObservedUSD, tc.acmeCents)
				assertKnownBalanceCents(t, "targetUsd", r.TargetUSD, 1_000_000)
				assertKnownBalanceCents(t, "varianceUsd", r.VarianceUSD, tc.wantVarUSD)
				assertIntPtr(t, "observedBps", r.ObservedBps, tc.wantObsBps)
				assertIntPtr(t, "targetBps", r.TargetBps, 1000)
				assertIntPtr(t, "varianceBps", r.VarianceBps, tc.wantVarBps)
			})
		}
	})

	t.Run("missing unvested RSU quote produces incomplete with unknown Balance and missing_equity_grant_quote", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		m := mandateEvalBasePayload()
		m.MonthlyInvestTarget = USDFromCents(0)
		m.MinUmbrellaCoverageRatioBps = 0
		mustSaveMandateForEval(t, h, m, "2026-01-01", "")

		if _, err := h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
			Grant: EquityGrant{
				ID:          "acme-unvested",
				Kind:        "rsu",
				Symbol:      "ACME",
				Owner:       "Alex",
				Employer:    "Acme Corp",
				GrantDate:   "2025-06-01",
				TotalShares: WholeShares(200),
				VestingSchedule: []EquityVestTranche{
					{ID: "tr-future", VestDate: "2027-06-01", Shares: WholeShares(200)},
				},
			},
		}); err != nil {
			t.Fatalf("SaveEquityGrant: %v", err)
		}

		res, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                  "2026-06-15",
			LiquidCashOverrideUSD: mandateUSDPtr(3_000_000),
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(missing quote): %v", err)
		}
		r := findMandateRule(t, res, MandateRuleMaxSingleStock)
		if r.Status != MandateStatusIncomplete || r.Material {
			t.Fatalf("missing quote status=%q material=%v, want incomplete/false", r.Status, r.Material)
		}
		assertMandateUnknownBalance(t, "missing quote observedUsd", r.ObservedUSD)
		assertMandateUnknownBalance(t, "missing quote targetUsd", r.TargetUSD)
		assertMandateUnknownBalance(t, "missing quote varianceUsd", r.VarianceUSD)
		if !hasMandateDiagCode(r.Diagnostics, "missing_equity_grant_quote") {
			t.Fatalf("expected missing_equity_grant_quote diagnostic, got %+v", r.Diagnostics)
		}
	})
}

func TestEvaluateMandateUmbrellaCoverageBoundaries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	newUmbrellaMandate := func() HouseholdMandate {
		m := mandateEvalBasePayload()
		m.MonthlyInvestTarget = USDFromCents(0)
		m.MinUmbrellaCoverageRatioBps = 15000         // 1.50x
		m.AlertMaterialityUSD = USDFromCents(100_000) // $1,000.00
		return m
	}

	t.Run("M-5a breach, M-5b employer-sponsored dependency warn, and portable pass", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		mustSaveRiskPerson(t, h, "alex", "Alex Rivera")
		mustSaveMandateForEval(t, h, newUmbrellaMandate(), "2026-01-01", "")
		mustSaveMandateUmbrellaPolicy(t, h, "umb-portable", 100_000_000, false) // $1,000,000.00 portable

		// M-5a: net worth $1,000,000 -> required $1,500,000; total $1,000,000 -> breach, -$500,000, -5000 bps, material=true.
		res5a, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                  "2026-06-15",
			LiquidCashOverrideUSD: mandateUSDPtr(3_000_000),
			NetWorthOverrideUSD:   mandateUSDPtr(100_000_000),
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(M-5a): %v", err)
		}
		r5a := findMandateRule(t, res5a, MandateRuleUmbrellaCoverage)
		if r5a.Status != MandateStatusBreach || !r5a.Material {
			t.Fatalf("M-5a status=%q material=%v, want breach/true", r5a.Status, r5a.Material)
		}
		assertKnownBalanceCents(t, "M-5a observedUsd", r5a.ObservedUSD, 100_000_000)
		assertKnownBalanceCents(t, "M-5a targetUsd", r5a.TargetUSD, 150_000_000)
		assertKnownBalanceCents(t, "M-5a varianceUsd", r5a.VarianceUSD, -50_000_000)
		assertIntPtr(t, "M-5a observedBps", r5a.ObservedBps, 10000)
		assertIntPtr(t, "M-5a targetBps", r5a.TargetBps, 15000)
		assertIntPtr(t, "M-5a varianceBps", r5a.VarianceBps, -5000)

		// M-5b: add $500,000 employerSponsored umbrella -> total $1.5M meets ratio, portable $1.0M short -> warn + diagnostic.
		mustSaveMandateUmbrellaPolicy(t, h, "umb-employer", 50_000_000, true)
		res5b, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                  "2026-06-15",
			LiquidCashOverrideUSD: mandateUSDPtr(3_000_000),
			NetWorthOverrideUSD:   mandateUSDPtr(100_000_000),
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(M-5b): %v", err)
		}
		r5b := findMandateRule(t, res5b, MandateRuleUmbrellaCoverage)
		if r5b.Status != MandateStatusWarn || !r5b.Material {
			t.Fatalf("M-5b status=%q material=%v, want warn/true", r5b.Status, r5b.Material)
		}
		assertKnownBalanceCents(t, "M-5b observedUsd", r5b.ObservedUSD, 100_000_000)
		assertKnownBalanceCents(t, "M-5b targetUsd", r5b.TargetUSD, 150_000_000)
		assertKnownBalanceCents(t, "M-5b varianceUsd", r5b.VarianceUSD, -50_000_000)
		assertIntPtr(t, "M-5b observedBps", r5b.ObservedBps, 10000)
		assertIntPtr(t, "M-5b targetBps", r5b.TargetBps, 15000)
		assertIntPtr(t, "M-5b varianceBps", r5b.VarianceBps, -5000)
		if !hasMandateDiagCode(r5b.Diagnostics, "employer_sponsored_umbrella_dependency") {
			t.Fatalf("M-5b expected employer_sponsored_umbrella_dependency diagnostic, got %+v", r5b.Diagnostics)
		}

		// Portable >= required -> pass, observedUsd=total ($2.0M), varianceUsd=+$500k, material=false.
		mustSaveMandateUmbrellaPolicy(t, h, "umb-portable-2", 50_000_000, false)
		resPass, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                  "2026-06-15",
			LiquidCashOverrideUSD: mandateUSDPtr(3_000_000),
			NetWorthOverrideUSD:   mandateUSDPtr(100_000_000),
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(umbrella pass): %v", err)
		}
		rPass := findMandateRule(t, resPass, MandateRuleUmbrellaCoverage)
		if rPass.Status != MandateStatusPass || rPass.Material {
			t.Fatalf("umbrella pass status=%q material=%v, want pass/false", rPass.Status, rPass.Material)
		}
		assertKnownBalanceCents(t, "umbrella pass observedUsd", rPass.ObservedUSD, 200_000_000)
		assertKnownBalanceCents(t, "umbrella pass targetUsd", rPass.TargetUSD, 150_000_000)
		assertKnownBalanceCents(t, "umbrella pass varianceUsd", rPass.VarianceUSD, 50_000_000)
		assertIntPtr(t, "umbrella pass observedBps", rPass.ObservedBps, 20000)
		assertIntPtr(t, "umbrella pass varianceBps", rPass.VarianceBps, 5000)

		// Net worth <= 0 -> not_applicable.
		resZeroNW, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                  "2026-06-15",
			LiquidCashOverrideUSD: mandateUSDPtr(3_000_000),
			NetWorthOverrideUSD:   mandateUSDPtr(0),
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(zero net worth): %v", err)
		}
		rZeroNW := findMandateRule(t, resZeroNW, MandateRuleUmbrellaCoverage)
		if rZeroNW.Status != MandateStatusNotApplicable || rZeroNW.Material {
			t.Fatalf("zero NW status=%q material=%v, want not_applicable/false", rZeroNW.Status, rZeroNW.Material)
		}
		assertKnownBalanceCents(t, "zero NW varianceUsd", rZeroNW.VarianceUSD, 0)
	})

	t.Run("M-5c unvalued RealEstateProperty produces incomplete without substituting purchasePrice", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		mustSaveRiskPerson(t, h, "alex", "Alex Rivera")
		mustSaveMandateForEval(t, h, newUmbrellaMandate(), "2026-01-01", "")
		mustSaveMandateUmbrellaPolicy(t, h, "umb-portable", 100_000_000, false)

		if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(3_000_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
			Property: RealEstateProperty{
				ID:                        "primary-home",
				Name:                      "Primary Residence",
				Kind:                      "primary_residence",
				Owner:                     "Alex Rivera",
				PurchaseDate:              "2022-05-01",
				PurchasePrice:             USDFromCents(65_000_000), // MUST NEVER be substituted
				PrimaryResidenceStartDate: "2022-05-01",
				PrimaryResidenceEndDate:   "2052-05-01",
			},
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty: %v", err)
		}

		// Without RealEstateMarketValues -> incomplete + missing_real_estate_valuation.
		res5c, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf: "2026-06-15",
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(M-5c): %v", err)
		}
		r5c := findMandateRule(t, res5c, MandateRuleUmbrellaCoverage)
		if r5c.Status != MandateStatusIncomplete || r5c.Material {
			t.Fatalf("M-5c status=%q material=%v, want incomplete/false", r5c.Status, r5c.Material)
		}
		assertMandateUnknownBalance(t, "M-5c observedUsd", r5c.ObservedUSD)
		assertMandateUnknownBalance(t, "M-5c targetUsd", r5c.TargetUSD)
		assertMandateUnknownBalance(t, "M-5c varianceUsd", r5c.VarianceUSD)
		if !hasMandateDiagCode(r5c.Diagnostics, "missing_real_estate_valuation") {
			t.Fatalf("M-5c expected missing_real_estate_valuation diagnostic, got %+v", r5c.Diagnostics)
		}
		if res5c.Complete || res5c.Summary.IncompleteCount != 1 {
			t.Fatalf("M-5c complete=%v summary=%+v", res5c.Complete, res5c.Summary)
		}

		// Supplying RealEstateMarketValues resolves net worth ($30k cash + $970k home = $1,000,000 -> breach).
		resValued, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf: "2026-06-15",
			RealEstateMarketValues: map[string]USD{
				"primary-home": USDFromCents(97_000_000),
			},
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(M-5c valued): %v", err)
		}
		rValued := findMandateRule(t, resValued, MandateRuleUmbrellaCoverage)
		if rValued.Status != MandateStatusBreach || !rValued.Material {
			t.Fatalf("M-5c valued status=%q material=%v, want breach/true", rValued.Status, rValued.Material)
		}
		assertKnownBalanceCents(t, "M-5c valued targetUsd", rValued.TargetUSD, 150_000_000)
	})
}

func TestEvaluateMandateBiTemporalSelectionNoMandateZeroMutationAndRace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("no mandate returns ErrNotFound and bi-temporal AsOf selects historical revision", func(t *testing.T) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		defer h.Close()

		// Empty store -> ErrNotFound.
		if _, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{AsOf: "2026-06-15"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("EvaluateMandate(empty) err = %v, want ErrNotFound", err)
		}

		// Rev 1 effective 2026-01-01: Floor $20k, Target $30k.
		m1 := mandateEvalBasePayload()
		m1.MonthlyInvestTarget = USDFromCents(0)
		m1.MinUmbrellaCoverageRatioBps = 0
		env1 := mustSaveMandateForEval(t, h, m1, "2026-01-01", "")

		// Rev 2 effective 2026-06-01: Floor $50k, Target $60k.
		m2 := m1
		m2.CashReserveFloor = USDFromCents(5_000_000)
		m2.CashReserveTarget = USDFromCents(6_000_000)
		env2 := mustSaveMandateForEval(t, h, m2, "2026-06-01", env1.Revision)

		// Archive effective 2026-09-01.
		if _, err := h.ArchiveHouseholdMandate(ctx, ArchiveHouseholdMandateRequest{
			EffectiveAt:      "2026-09-01",
			ExpectedRevision: env2.Revision,
		}); err != nil {
			t.Fatalf("ArchiveHouseholdMandate: %v", err)
		}

		// Before rev 1 -> ErrNotFound.
		if _, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{AsOf: "2025-12-31"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("EvaluateMandate(2025-12-31) err = %v, want ErrNotFound", err)
		}

		// As of 2026-05-15 -> selects rev 1 (cash $35k passes $30k target!).
		res1, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                  "2026-05-15",
			LiquidCashOverrideUSD: mandateUSDPtr(3_500_000),
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(2026-05-15): %v", err)
		}
		if res1.MandateRevision != env1.Revision || res1.MandateEffectiveAt != "2026-01-01" {
			t.Fatalf("rev1 selection mismatch: rev=%s eff=%s", res1.MandateRevision, res1.MandateEffectiveAt)
		}
		if r := findMandateRule(t, res1, MandateRuleCashReserve); r.Status != MandateStatusPass {
			t.Fatalf("rev1 cash_reserve status = %q, want pass", r.Status)
		}

		// As of 2026-06-15 -> selects rev 2 (cash $35k breaches $50k floor!).
		res2, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
			AsOf:                  "2026-06-15",
			LiquidCashOverrideUSD: mandateUSDPtr(3_500_000),
		})
		if err != nil {
			t.Fatalf("EvaluateMandate(2026-06-15): %v", err)
		}
		if res2.MandateRevision != env2.Revision || res2.MandateEffectiveAt != "2026-06-01" {
			t.Fatalf("rev2 selection mismatch: rev=%s eff=%s", res2.MandateRevision, res2.MandateEffectiveAt)
		}
		if r := findMandateRule(t, res2, MandateRuleCashReserve); r.Status != MandateStatusBreach || !r.Material {
			t.Fatalf("rev2 cash_reserve status=%q material=%v, want breach/true", r.Status, r.Material)
		}

		// As of 2026-09-01 (archived) -> ErrNotFound.
		if _, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{AsOf: "2026-09-01"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("EvaluateMandate(2026-09-01 archived) err = %v, want ErrNotFound", err)
		}
	})

	runReadOnlyAndConcurrency := func(t *testing.T, baseStore household.Store) {
		t.Helper()
		counter := &countingRiskStore{Store: baseStore}
		h, err := WithStore(counter)
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}

		mustSaveRiskPerson(t, h, "alex", "Alex Rivera")
		m := mandateEvalBasePayload()
		mustSaveMandateForEval(t, h, m, "2026-01-01", "")
		mustSaveMandateUmbrellaPolicy(t, h, "umb-1", 150_000_000, false)
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(3_500_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "acct-1",
				Name:        "Core Portfolio",
				Owners:      []string{"Alex"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Stock", Symbol: "VTI", Value: USDFromCents(6_000_000), AssetClass: "us_equity"},
					{Name: "Intl Stock", Symbol: "VXUS", Value: USDFromCents(2_000_000), AssetClass: "intl_equity"},
					{Name: "Bonds", Symbol: "BND", Value: USDFromCents(2_000_000), AssetClass: "bonds"},
				},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}
		if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
			ID:        "f-1",
			Date:      "2026-06-05",
			ToAccount: "acct-1",
			Amount:    USDFromCents(250_000),
		}); err != nil {
			t.Fatalf("SaveInvestmentFlow: %v", err)
		}

		stateBefore, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatalf("StateSummary(before): %v", err)
		}
		viewsBefore := counter.views.Load()
		updatesBefore := counter.updates.Load()

		req := EvaluateMandateRequest{
			AsOf:                      "2026-06-15",
			ExcludeDiversifiedSymbols: []string{"VTI", "VXUS", "BND"},
		}
		res, err := h.EvaluateMandate(ctx, req)
		if err != nil {
			t.Fatalf("EvaluateMandate: %v", err)
		}
		if gotViews := counter.views.Load() - viewsBefore; gotViews != 1 {
			t.Fatalf("EvaluateMandate opened %d View transactions, want exactly 1", gotViews)
		}
		if gotUpdates := counter.updates.Load() - updatesBefore; gotUpdates != 0 {
			t.Fatalf("EvaluateMandate opened %d Update transactions, want 0", gotUpdates)
		}
		if res.SnapshotDigest != stateBefore.Digest {
			t.Fatalf("SnapshotDigest = %q, want StateSummary.Digest %q", res.SnapshotDigest, stateBefore.Digest)
		}
		if res.OverallStatus != MandateStatusPass || !res.Complete || res.Summary.PassCount != 4 || res.Summary.NotApplicableCount != 1 {
			t.Fatalf("unexpected full pass result: overall=%q complete=%v summary=%+v", res.OverallStatus, res.Complete, res.Summary)
		}

		// Strict JSON round-trip check.
		rawJSON, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("Marshal result: %v", err)
		}
		var roundTrip EvaluateMandateResult
		if err := json.Unmarshal(rawJSON, &roundTrip); err != nil {
			t.Fatalf("Unmarshal result failed: %v", err)
		}

		// Concurrent -race execution across 8 goroutines must be deterministic and read-only.
		const workers = 8
		errs := make(chan error, workers)
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got, err := h.EvaluateMandate(ctx, req)
				if err != nil {
					errs <- err
					return
				}
				b, err := json.Marshal(got)
				if err != nil {
					errs <- err
					return
				}
				if string(b) != string(rawJSON) {
					errs <- fmt.Errorf("concurrent result mismatch: got %s, want %s", string(b), string(rawJSON))
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}

		if gotUpdates := counter.updates.Load() - updatesBefore; gotUpdates != 0 {
			t.Fatalf("concurrent EvaluateMandate triggered %d Update transactions, want 0", gotUpdates)
		}
		stateAfter, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatalf("StateSummary(after): %v", err)
		}
		if stateAfter.Digest != stateBefore.Digest {
			t.Fatalf("StateSummary digest mutated: before=%s after=%s", stateBefore.Digest, stateAfter.Digest)
		}
	}

	t.Run("single View, zero mutation, SnapshotDigest, JSON round-trip, and -race concurrency on Memory", func(t *testing.T) {
		runReadOnlyAndConcurrency(t, memory.New())
	})

	t.Run("single View, zero mutation, SnapshotDigest, JSON round-trip, and -race concurrency on SQLite", func(t *testing.T) {
		requireSQLite(t)
		opened, err := Open(ctx, filepath.Join(t.TempDir(), "mandate-eval.sqlite"))
		if err != nil {
			t.Fatalf("Open(sqlite): %v", err)
		}
		defer opened.Close()
		runReadOnlyAndConcurrency(t, opened.db)
	})
}

func TestEvaluateMandateGoalAlignment(t *testing.T) {
	ctx := t.Context()
	usd := func(s string) USD {
		v, err := ParseUSD(s)
		if err != nil {
			t.Fatalf("ParseUSD(%q): %v", s, err)
		}
		return v
	}
	usdPtr := func(s string) *USD {
		v := usd(s)
		return &v
	}

	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Save base HouseholdMandate.
	if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload: HouseholdMandate{
			CashReserveFloor:    usd("15000.00"),
			CashReserveTarget:   usd("30000.00"),
			MonthlyInvestTarget: usd("2500.00"),
			AllocationTargets: []MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
			},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 0,
			TaxPriorityOrder: []string{
				TaxPriorityEmergencyCash,
				TaxPriority401kMatch,
				TaxPriority529,
				TaxPriorityTaxableBrokerage,
			},
			AlertMaterialityUSD: usd("500.00"),
			FamilyPriorities:    []string{"Emergency reserve", "Retirement"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Save entity and investment accounts used by goals.
	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload:     HouseholdEntity{ID: "pat", Kind: HouseholdEntityPerson, DisplayName: "Pat"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, acct := range []InvestmentAccount{
		{ID: "401k-pat", Name: "Pat 401k", Owners: []string{"Pat"}, Institution: "Example", Kind: "401k", AsOf: "2026-06-01", Balance: KnownBalance(usd("100000.00")), Holdings: []InvestmentHolding{
			{Name: "US Eq", Value: usd("70000.00"), AssetClass: "us_equity"},
			{Name: "Bonds", Value: usd("30000.00"), AssetClass: "bonds"},
		}},
		{ID: "529-maya", Name: "Maya 529", Owners: []string{"Pat"}, Institution: "Example", Kind: "529", AsOf: "2026-06-01", Balance: KnownBalance(usd("20000.00")), Holdings: []InvestmentHolding{
			{Name: "US Eq", Value: usd("14000.00"), AssetClass: "us_equity"},
			{Name: "Bonds", Value: usd("6000.00"), AssetClass: "bonds"},
		}},
		{ID: "brok-joint", Name: "Joint Brokerage", Owners: []string{"Pat"}, Institution: "Example", Kind: "brokerage", AsOf: "2026-06-01", Balance: KnownBalance(usd("50000.00")), Holdings: []InvestmentHolding{
			{Name: "US Eq", Value: usd("35000.00"), AssetClass: "us_equity"},
			{Name: "Bonds", Value: usd("15000.00"), AssetClass: "bonds"},
		}},
		{ID: "hsa-pat", Name: "Pat HSA", Owners: []string{"Pat"}, Institution: "Example", Kind: "hsa", AsOf: "2026-06-01", Balance: KnownBalance(usd("10000.00")), Holdings: []InvestmentHolding{
			{Name: "US Eq", Value: usd("7000.00"), AssetClass: "us_equity"},
			{Name: "Bonds", Value: usd("3000.00"), AssetClass: "bonds"},
		}},
	} {
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: acct}); err != nil {
			t.Fatal(err)
		}
	}

	req := EvaluateMandateRequest{
		AsOf:                  "2026-06-30",
		LiquidCashOverrideUSD: usdPtr("30000.00"),
	}

	// 1. Zero active goals -> GoalAlignment is nil and omitted from JSON.
	baseRes, err := h.EvaluateMandate(ctx, req)
	if err != nil {
		t.Fatalf("EvaluateMandate(0 goals): %v", err)
	}
	if baseRes.GoalAlignment != nil {
		t.Fatalf("expected nil GoalAlignment with 0 active goals, got %+v", baseRes.GoalAlignment)
	}
	baseRaw, err := json.Marshal(baseRes)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(baseRaw), "goalAlignment") {
		t.Fatalf("expected goalAlignment omitted from JSON when 0 active goals, got %s", baseRaw)
	}

	// 2. Save aligned active goals effective 2026-06-01 (bi-temporal check: omitted on 2026-05-31, populated on 2026-06-30).
	for _, g := range []HouseholdGoal{
		{
			ID:                "goal-er",
			Name:              "Emergency Reserve",
			Category:          GoalCategoryEmergencyReserve,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityEssential,
			PriorityRank:      1,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(usd("30000.00")),
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2026-12-31",
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
			OwnerEntityIDs:    []string{"pat"},
			FundingSources: []GoalFundingSource{{
				SourceKind:                 GoalFundingSourceBudgetCash,
				SourceRef:                  HouseholdGoalBudgetCashRef,
				AllocationBps:              10000,
				PlannedMonthlyContribution: usdPtr("500.00"),
			}},
		},
		{
			ID:                "goal-ret",
			Name:              "Retirement",
			Category:          GoalCategoryRetirement,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityEssential,
			PriorityRank:      2,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(usd("1500000.00")),
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2045-06-30",
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFlexible, TimingFlexibility: GoalTimingFlexibilityFlexibleYears, MaxDelayMonths: 24},
			OwnerEntityIDs:    []string{"pat"},
			FundingSources: []GoalFundingSource{{
				SourceKind:                 GoalFundingSourceInvestmentAccount,
				SourceRef:                  "401k-pat",
				AllocationBps:              10000,
				PlannedMonthlyContribution: usdPtr("2000.00"),
			}},
		},
		{
			ID:                "goal-edu",
			Name:              "College 529",
			Category:          GoalCategoryEducation,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityImportant,
			PriorityRank:      1,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(usd("100000.00")),
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2036-06-30",
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFlexible, TimingFlexibility: GoalTimingFlexibilityFixed},
			OwnerEntityIDs:    []string{"pat"},
			FundingSources: []GoalFundingSource{{
				SourceKind:                 GoalFundingSourceInvestmentAccount,
				SourceRef:                  "529-maya",
				AllocationBps:              10000,
				PlannedMonthlyContribution: usdPtr("600.00"),
			}},
		},
	} {
		if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{EffectiveAt: "2026-06-01", Payload: g}); err != nil {
			t.Fatalf("SaveHouseholdGoal(%s): %v", g.ID, err)
		}
	}

	// Before goal effective date -> GoalAlignment still omitted.
	beforeRes, err := h.EvaluateMandate(ctx, EvaluateMandateRequest{
		AsOf:                  "2026-05-31",
		LiquidCashOverrideUSD: usdPtr("30000.00"),
	})
	if err != nil {
		t.Fatalf("EvaluateMandate(before goals): %v", err)
	}
	if beforeRes.GoalAlignment != nil {
		t.Fatalf("expected nil GoalAlignment before goal effectiveAt, got %+v", beforeRes.GoalAlignment)
	}

	// On 2026-06-30 -> all 5 rules remain identical to baseRes, and GoalAlignment is populated & aligned.
	alignedRes, err := h.EvaluateMandate(ctx, req)
	if err != nil {
		t.Fatalf("EvaluateMandate(aligned goals): %v", err)
	}
	if alignedRes.OverallStatus != baseRes.OverallStatus || alignedRes.Complete != baseRes.Complete || alignedRes.Summary != baseRes.Summary {
		t.Fatalf("5-rule summary changed after adding goals: got (%q,%v,%+v), want (%q,%v,%+v)",
			alignedRes.OverallStatus, alignedRes.Complete, alignedRes.Summary,
			baseRes.OverallStatus, baseRes.Complete, baseRes.Summary)
	}
	if !reflect.DeepEqual(alignedRes.Rules, baseRes.Rules) {
		t.Fatalf("5 canonical rules mutated after adding goals:\ngot:  %+v\nwant: %+v", alignedRes.Rules, baseRes.Rules)
	}
	ga := alignedRes.GoalAlignment
	if ga == nil {
		t.Fatal("expected non-nil GoalAlignment when active goals exist")
	}
	if ga.ActiveGoalCount != 3 || ga.EmergencyReserveGoalCount != 1 || ga.ConflictCount != 0 {
		t.Fatalf("unexpected counts: %+v", ga)
	}
	if ga.EmergencyReserveAlignment != MandateGoalAlignmentAligned {
		t.Fatalf("EmergencyReserveAlignment = %q, want aligned", ga.EmergencyReserveAlignment)
	}
	if got, ok := ga.EmergencyReserveGoalTargetUSD.Value(); !ok || got != usd("30000.00") {
		t.Fatalf("EmergencyReserveGoalTargetUSD = (%v, %v), want $30000.00", got, ok)
	}
	if ga.EmergencyReserveVarianceFloor == nil || ga.EmergencyReserveVarianceTarget == nil {
		t.Fatalf("expected floor/target variances populated: %+v", ga)
	}
	if v, ok := ga.EmergencyReserveVarianceFloor.Value(); !ok || v != usd("15000.00") {
		t.Fatalf("variance floor = (%v, %v), want $15000.00", v, ok)
	}
	if v, ok := ga.EmergencyReserveVarianceTarget.Value(); !ok || v != usd("0.00") {
		t.Fatalf("variance target = (%v, %v), want $0.00", v, ok)
	}
	if ga.TotalPlannedMonthlyUSD != usd("3100.00") || ga.PlannedMonthlyInvestmentUSD != usd("2600.00") ||
		ga.MonthlyInvestTargetUSD != usd("2500.00") || ga.MonthlyInvestVarianceUSD != usd("100.00") ||
		ga.MonthlyInvestAlignment != MandateGoalAlignmentAligned {
		t.Fatalf("unexpected monthly invest alignment: %+v", ga)
	}
	if ga.TaxPriorityAlignment != MandateGoalAlignmentAligned {
		t.Fatalf("TaxPriorityAlignment = %q, want aligned (diags=%+v)", ga.TaxPriorityAlignment, ga.Diagnostics)
	}
	wantTokens := []string{TaxPriorityEmergencyCash, TaxPriority401kMatch, TaxPriority529}
	if !slices.Equal(ga.AlignedTaxPriorityTokens, wantTokens) {
		t.Fatalf("AlignedTaxPriorityTokens = %v, want %v", ga.AlignedTaxPriorityTokens, wantTokens)
	}
	if len(ga.Diagnostics) != 0 {
		t.Fatalf("expected 0 alignment diagnostics for aligned goals, got %+v", ga.Diagnostics)
	}

	// Strict JSON round-trip with GoalAlignment present.
	alignedRaw, err := json.Marshal(alignedRes)
	if err != nil {
		t.Fatal(err)
	}
	var rt EvaluateMandateResult
	if err := json.Unmarshal(alignedRaw, &rt); err != nil {
		t.Fatalf("strict UnmarshalJSON(EvaluateMandateResult with goalAlignment): %v", err)
	}
	if !reflect.DeepEqual(rt.GoalAlignment, ga) {
		t.Fatalf("round-trip GoalAlignment mismatch:\ngot:  %+v\nwant: %+v", rt.GoalAlignment, ga)
	}

	// 3. Test misalignments: emergency_reserve below floor, monthly investment below target,
	// shared-source overallocation (>10000 bps), unlisted tax bucket (hsa), and priority inversion.
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		EffectiveAt:      "2026-06-15",
		ExpectedRevision: "1",
		Payload: HouseholdGoal{
			ID:                "goal-er",
			Name:              "Emergency Reserve",
			Category:          GoalCategoryEmergencyReserve,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityImportant, // lower priority than essential taxable brokerage -> inversion!
			PriorityRank:      1,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(usd("10000.00")), // below $15,000 floor!
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2026-12-31",
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
			OwnerEntityIDs:    []string{"pat"},
			FundingSources: []GoalFundingSource{{
				SourceKind:                 GoalFundingSourceBudgetCash,
				SourceRef:                  HouseholdGoalBudgetCashRef,
				AllocationBps:              10000,
				PlannedMonthlyContribution: usdPtr("200.00"),
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		EffectiveAt:      "2026-06-15",
		ExpectedRevision: "1",
		Payload: HouseholdGoal{
			ID:                "goal-ret",
			Name:              "Retirement",
			Category:          GoalCategoryRetirement,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityEssential,
			PriorityRank:      2,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(usd("1500000.00")),
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2045-06-30",
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFlexible, TimingFlexibility: GoalTimingFlexibilityFlexibleYears, MaxDelayMonths: 24},
			OwnerEntityIDs:    []string{"pat"},
			FundingSources: []GoalFundingSource{{
				SourceKind:                 GoalFundingSourceInvestmentAccount,
				SourceRef:                  "401k-pat",
				AllocationBps:              7000,
				PlannedMonthlyContribution: usdPtr("1000.00"),
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Add competing essential goal funding brokerage (inversion vs important emergency_reserve) + HSA (unlisted) + overlapping 401k (7000+5000=12000 bps conflict).
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		EffectiveAt: "2026-06-15",
		Payload: HouseholdGoal{
			ID:                "goal-home",
			Name:              "Vacation Home",
			Category:          GoalCategoryHomePurchase,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityEssential,
			PriorityRank:      1,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(usd("200000.00")),
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2030-06-30",
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
			OwnerEntityIDs:    []string{"pat"},
			FundingSources: []GoalFundingSource{
				{SourceKind: GoalFundingSourceInvestmentAccount, SourceRef: "brok-joint", AllocationBps: 10000, PlannedMonthlyContribution: usdPtr("300.00")},
				{SourceKind: GoalFundingSourceInvestmentAccount, SourceRef: "hsa-pat", AllocationBps: 10000},
				{SourceKind: GoalFundingSourceInvestmentAccount, SourceRef: "401k-pat", AllocationBps: 5000},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	misRes, err := h.EvaluateMandate(ctx, req)
	if err != nil {
		t.Fatalf("EvaluateMandate(misaligned): %v", err)
	}
	mga := misRes.GoalAlignment
	if mga == nil {
		t.Fatal("expected non-nil GoalAlignment on misaligned goals")
	}
	if mga.ActiveGoalCount != 4 || mga.ConflictCount != 1 {
		t.Fatalf("expected activeGoalCount=4 conflictCount=1, got %+v", mga)
	}
	if mga.EmergencyReserveAlignment != MandateGoalAlignmentBelowFloor {
		t.Fatalf("EmergencyReserveAlignment = %q, want below_floor", mga.EmergencyReserveAlignment)
	}
	if v, ok := mga.EmergencyReserveVarianceFloor.Value(); !ok || v != usd("-5000.00") {
		t.Fatalf("EmergencyReserveVarianceFloor = (%v, %v), want -$5000.00", v, ok)
	}
	// Planned investment = 1000 (401k) + 600 (529) + 300 (brok) = 1900 vs 2500 target -> -$600.00 below_target.
	if mga.PlannedMonthlyInvestmentUSD != usd("1900.00") || mga.MonthlyInvestVarianceUSD != usd("-600.00") || mga.MonthlyInvestAlignment != MandateGoalAlignmentBelowTarget {
		t.Fatalf("unexpected monthly invest misalignment: %+v", mga)
	}
	if mga.TaxPriorityAlignment != MandateGoalAlignmentMisaligned {
		t.Fatalf("TaxPriorityAlignment = %q, want misaligned", mga.TaxPriorityAlignment)
	}
	diagCodes := map[string]bool{}
	for _, d := range mga.Diagnostics {
		diagCodes[d.Code] = true
	}
	for _, wantCode := range []string{
		"emergency_reserve_goal_below_floor",
		"planned_investment_below_monthly_target",
		"goal_conflict_overallocated_funding_source",
		"goal_tax_priority_unlisted",
		"goal_tax_priority_inversion",
	} {
		if !diagCodes[wantCode] {
			t.Fatalf("missing expected goal alignment diagnostic %q in %+v", wantCode, mga.Diagnostics)
		}
	}

	// 4. With an active baseline plan present, EvaluateMandate reuses evaluateGoalFeasibilityTx
	// to surface both overallocated_funding_source and savings_capacity_deficit conflicts,
	// while still leaving the 5 canonical mandate rules untouched.
	brokBps := 600
	if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
		EffectiveAt: "2026-01-01",
		Payload: BaselineFinancialPlan{
			ID:     BaselinePlanDefaultID,
			Name:   "Default Plan",
			Status: BaselinePlanStatusActive,
			Bindings: BaselineObservationBindings{
				BudgetCashMode:                  BaselineBudgetCashModeLive,
				BindAllActiveInvestmentAccounts: true,
				BindAllActiveGoals:              true,
				IncomeSource:                    BaselineCashFlowSourceAssumptionOnly,
				ExpenseSource:                   BaselineCashFlowSourceAssumptionOnly,
			},
			Assumptions: BaselinePlanAssumptions{
				AssumptionsReviewedAt:         "2026-06-01",
				MaxAssumptionAgeDays:          180,
				HorizonMonths:                 120,
				ExpectedReturnsBps:            BaselineReturnAssumptions{CashBps: &brokBps, TaxableBrokerageBps: &brokBps, TaxDeferredBps: &brokBps, TaxFreeRothBps: &brokBps, Education529Bps: &brokBps},
				AssumedMonthlySavingsCapacity: usdPtr("500.00"),
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	planRes, err := h.EvaluateMandate(ctx, req)
	if err != nil {
		t.Fatalf("EvaluateMandate(with baseline plan): %v", err)
	}
	if !reflect.DeepEqual(planRes.Rules, baseRes.Rules) {
		t.Fatalf("5 canonical rules mutated after adding baseline plan")
	}
	if planRes.GoalAlignment == nil || planRes.GoalAlignment.ConflictCount < 2 {
		t.Fatalf("expected >= 2 conflicts with baseline plan capacity deficit, got %+v", planRes.GoalAlignment)
	}
	planDiagCodes := map[string]bool{}
	for _, d := range planRes.GoalAlignment.Diagnostics {
		planDiagCodes[d.Code] = true
	}
	for _, wantCode := range []string{
		"goal_conflict_overallocated_funding_source",
		"goal_conflict_savings_capacity_deficit",
	} {
		if !planDiagCodes[wantCode] {
			t.Fatalf("missing expected baseline-plan conflict diagnostic %q in %+v", wantCode, planRes.GoalAlignment.Diagnostics)
		}
	}

	// 5. Unknown targetAmount on an active emergency_reserve goal yields incomplete alignment without fabricating zero.
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		EffectiveAt:      "2026-06-20",
		ExpectedRevision: "2",
		Payload: HouseholdGoal{
			ID:                "goal-er",
			Name:              "Emergency Reserve",
			Category:          GoalCategoryEmergencyReserve,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityEssential,
			PriorityRank:      1,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      Balance{}, // unknown
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2026-12-31",
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
			OwnerEntityIDs:    []string{"pat"},
			FundingSources: []GoalFundingSource{{
				SourceKind:    GoalFundingSourceBudgetCash,
				SourceRef:     HouseholdGoalBudgetCashRef,
				AllocationBps: 10000,
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	unkRes, err := h.EvaluateMandate(ctx, req)
	if err != nil {
		t.Fatalf("EvaluateMandate(unknown ER target): %v", err)
	}
	if unkRes.GoalAlignment == nil || unkRes.GoalAlignment.EmergencyReserveAlignment != MandateGoalAlignmentIncomplete {
		t.Fatalf("expected EmergencyReserveAlignment=incomplete for unknown targetAmount, got %+v", unkRes.GoalAlignment)
	}
	if _, ok := unkRes.GoalAlignment.EmergencyReserveGoalTargetUSD.Value(); ok {
		t.Fatalf("expected unknown EmergencyReserveGoalTargetUSD, got %+v", unkRes.GoalAlignment.EmergencyReserveGoalTargetUSD)
	}
	if unkRes.GoalAlignment.EmergencyReserveVarianceFloor != nil || unkRes.GoalAlignment.EmergencyReserveVarianceTarget != nil {
		t.Fatalf("expected nil floor/target variances when ER target is unknown, got %+v", unkRes.GoalAlignment)
	}
	if !hasMandateDiagCode(unkRes.GoalAlignment.Diagnostics, "emergency_reserve_goal_unknown_target") {
		t.Fatalf("expected emergency_reserve_goal_unknown_target diagnostic, got %+v", unkRes.GoalAlignment.Diagnostics)
	}
}
