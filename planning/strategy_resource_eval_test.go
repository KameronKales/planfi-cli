package planning

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

func testStrategyAction(id, kind string, resEffects []ActionResourceEffect, portfolioEffects []ActionPortfolioDelta, goalIDs, dependsOn, incompatibleWith []string) CandidateFinancialAction {
	if resEffects == nil {
		resEffects = []ActionResourceEffect{}
	}
	if goalIDs == nil {
		goalIDs = []string{}
	}
	if dependsOn == nil {
		dependsOn = []string{}
	}
	if incompatibleWith == nil {
		incompatibleWith = []string{}
	}
	return CandidateFinancialAction{
		ID:               id,
		Kind:             kind,
		SourceOp:         "custom-test",
		Title:            "Action " + id,
		Summary:          "Test action " + id,
		AffectedAccounts: []string{},
		AffectedEntities: []string{},
		ResourceEffects:  resEffects,
		BucketEffects:    []ActionBucketEffect{},
		PortfolioEffects: portfolioEffects,
		Horizon: ActionHorizon{
			StartDate:     "2026-06-15",
			HorizonMonths: 12,
		},
		GoalIDs:          goalIDs,
		EvidenceRefs:     []string{},
		DependsOn:        dependsOn,
		IncompatibleWith: incompatibleWith,
		Authorization: ActionAuthorizationSpec{
			Requirement: StrategyAuthExplicitHumanApproval,
		},
		Provenance: ActionEngineProvenance{
			HouseholdStateDigest: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			AsOf:                 "2026-06-15",
			Caveats:              []string{},
		},
	}
}

func openTestHousehold(t *testing.T, s household.Store) *Household {
	t.Helper()
	h, err := WithStore(s)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	return h
}

func hydrateResourceSnapshotForTest(t *testing.T, h *Household, asOf, baselinePlanID, throughMonth string) *strategyResourceSnapshot {
	t.Helper()
	var snap *strategyResourceSnapshot
	err := h.db.View(t.Context(), func(tx household.Reader) error {
		var err error
		snap, err = hydrateStrategyResourceSnapshotTx(t.Context(), tx, h.path, asOf, baselinePlanID, throughMonth)
		return err
	})
	if err != nil {
		t.Fatalf("hydrateStrategyResourceSnapshotTx: %v", err)
	}
	return snap
}

func findViolationByCode(vs []ConstraintViolation, code string) (ConstraintViolation, bool) {
	for _, v := range vs {
		if v.Code == code {
			return v, true
		}
	}
	return ConstraintViolation{}, false
}

func TestStrategyConstraintEvaluator(t *testing.T) {
	t.Run("WorkedCase1_SingleDollarCashAndReserveFloorBoundary", func(t *testing.T) {
		ctx := t.Context()
		spy := &strategyWriteSpyStore{inner: memory.New()}
		h := openTestHousehold(t, spy)

		// Opening cash $25,000.00 on 2026-06-15 with a scheduled $2,000.00 trough dip
		// on 2026-06-25 -> baseline troughCash = $23,000.00.
		if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(2_500_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveEntry(ctx, Entry{
			ID:        "june-property-bill",
			Name:      "Scheduled June Bill",
			Kind:      Expense,
			Frequency: Once,
			StartDate: "2026-06-25",
			Amount:    USDFromCents(200_000),
		}, ""); err != nil {
			t.Fatalf("SaveEntry: %v", err)
		}

		// Active HouseholdMandate: floor $15,000.00, target $20,000.00 -> deployableCash = $8,000.00.
		if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			EffectiveAt: "2026-01-01",
			Payload: HouseholdMandate{
				CashReserveFloor:            USDFromCents(1_500_000),
				CashReserveTarget:           USDFromCents(2_000_000),
				MonthlyInvestTarget:         USDFromCents(100_000),
				AllocationTargets:           []MandateAllocationTarget{{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500}, {AssetClass: "bonds", TargetBps: 4000, BandBps: 500}},
				MaxSingleStockBps:           1500,
				MinUmbrellaCoverageRatioBps: 10000,
				TaxPriorityOrder:            []string{TaxPriorityEmergencyCash, TaxPriorityHighInterestDebt, TaxPriorityHSA, TaxPriority529},
				AlertMaterialityUSD:         USDFromCents(10_000),
				FamilyPriorities:            []string{"Maintain reserve floor"},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate: %v", err)
		}

		writesBefore := spy.updateCalls.Load()
		snap := hydrateResourceSnapshotForTest(t, h, "2026-06-15", "", "2026-07")
		if spy.updateCalls.Load() != writesBefore {
			t.Fatalf("read-only hydration performed storage writes: got %d, want %d", spy.updateCalls.Load(), writesBefore)
		}

		if obs, ok := snap.observedLiquidCash.Value(); !ok || obs.Cents() != 2_500_000 {
			t.Fatalf("observedLiquidCash = (%v, %v), want $25,000.00", obs, ok)
		}
		if tr, ok := snap.troughCash.Value(); !ok || tr.Cents() != 2_300_000 {
			t.Fatalf("troughCash = (%v, %v), want $23,000.00", tr, ok)
		}
		if dep, ok := snap.deployableCash.Value(); !ok || dep.Cents() != 800_000 {
			t.Fatalf("deployableCash = (%v, %v), want $8,000.00", dep, ok)
		}

		actDebt := testStrategyAction("act-debt", "debt_extra_payment", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(500_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		act529 := testStrategyAction("act-529", "education_529_contribution", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(300_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		act529Plus1c := testStrategyAction("act-529-1c", "education_529_contribution", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(300_001), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		actHSA := testStrategyAction("act-hsa", "hsa_contribution", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(450_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)

		catalog := map[string]CandidateFinancialAction{
			actDebt.ID:      actDebt,
			act529.ID:       act529,
			act529Plus1c.ID: act529Plus1c,
			actHSA.ID:       actHSA,
		}

		// S1 ($8,000.00): exact floor boundary -> feasible (zero blocking violations),
		// remaining deployable $0.00, warning mandate_cash_reserve_below_target ($5,000.00 below target).
		s1Out, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S1", Name: "Debt + 529", ActionIDs: []string{"act-debt", "act-529"}},
			ActionByID: catalog,
		})
		if err != nil {
			t.Fatalf("evaluate S1: %v", err)
		}
		if len(s1Out.Violations) != 0 {
			t.Fatalf("S1 blocking violations = %+v, want none", s1Out.Violations)
		}
		w, ok := findViolationByCode(s1Out.Warnings, StrategyViolationMandateCashReserveBelowTgt)
		if !ok || w.Severity != StrategyViolationSeverityWarning || w.ExcessAmount == nil || w.ExcessAmount.Cents() != 500_000 {
			t.Fatalf("S1 below-target warning = (%+v, %v), want $5,000.00 gap warning", w, ok)
		}
		if s1Out.MandateCompliance.Status != MandateStatusWarn || s1Out.MandateCompliance.BreachesCashFloor || !s1Out.MandateCompliance.BelowCashTarget {
			t.Fatalf("S1 MandateCompliance = %+v, want warn/belowTarget/noFloorBreach", s1Out.MandateCompliance)
		}
		if len(s1Out.ResourceAllocations) != 1 || s1Out.ResourceAllocations[0].Overallocated {
			t.Fatalf("S1 ResourceAllocations = %+v, want single non-overallocated entry", s1Out.ResourceAllocations)
		}
		if rem, ok := s1Out.ResourceAllocations[0].Remaining.Value(); !ok || rem.Cents() != 0 {
			t.Fatalf("S1 remaining deployable = (%v, %v), want $0.00", rem, ok)
		}

		// S1+1c ($8,000.01): infeasible at 1-cent boundary with resource_overallocated ($0.01)
		// AND mandate_cash_reserve_breach ($0.01).
		s1PlusOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S1-plus-1c", Name: "Debt + 529 + 1c", ActionIDs: []string{"act-debt", "act-529-1c"}},
			ActionByID: catalog,
		})
		if err != nil {
			t.Fatalf("evaluate S1+1c: %v", err)
		}
		vOver, ok := findViolationByCode(s1PlusOut.Violations, StrategyViolationResourceOverallocated)
		if !ok || vOver.ExcessAmount == nil || vOver.ExcessAmount.Cents() != 1 {
			t.Fatalf("S1+1c resource_overallocated = (%+v, %v), want $0.01 deficit", vOver, ok)
		}
		vFloor, ok := findViolationByCode(s1PlusOut.Violations, StrategyViolationMandateCashReserveBreach)
		if !ok || vFloor.ExcessAmount == nil || vFloor.ExcessAmount.Cents() != 1 {
			t.Fatalf("S1+1c mandate_cash_reserve_breach = (%+v, %v), want $0.01 breach", vFloor, ok)
		}
		if s1PlusOut.MandateCompliance.Status != MandateStatusBreach || !s1PlusOut.MandateCompliance.BreachesCashFloor {
			t.Fatalf("S1+1c MandateCompliance = %+v, want breach", s1PlusOut.MandateCompliance)
		}

		// S2 ($9,500.00): infeasible with $1,500.00 deficit and $1,500.00 reserve floor breach.
		s2Out, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S2", Name: "Debt + HSA", ActionIDs: []string{"act-debt", "act-hsa"}},
			ActionByID: catalog,
		})
		if err != nil {
			t.Fatalf("evaluate S2: %v", err)
		}
		vS2Over, ok := findViolationByCode(s2Out.Violations, StrategyViolationResourceOverallocated)
		if !ok || vS2Over.ExcessAmount == nil || vS2Over.ExcessAmount.Cents() != 150_000 {
			t.Fatalf("S2 resource_overallocated = (%+v, %v), want $1,500.00 deficit", vS2Over, ok)
		}
		vS2Floor, ok := findViolationByCode(s2Out.Violations, StrategyViolationMandateCashReserveBreach)
		if !ok || vS2Floor.ExcessAmount == nil || vS2Floor.ExcessAmount.Cents() != 150_000 {
			t.Fatalf("S2 mandate_cash_reserve_breach = (%+v, %v), want $1,500.00 breach", vS2Floor, ok)
		}

		// Extra cash-tax debit feedback (Worked Case 3 resource-ledger boundary):
		// $5,000.00 direct cash + $3,100.00 injected cash-tax debit = $8,100.00 > $8,000.00 -> $100.00 deficit.
		taxOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-tax-feedback", Name: "Cash + Tax Feedback", ActionIDs: []string{"act-debt"}},
			ActionByID: catalog,
			ExtraResourceDebits: []strategyExtraResourceDebit{
				{
					ResourceRef:   StrategyResourceHouseholdCash,
					Timing:        StrategyTimingUpfront,
					Amount:        USDFromCents(310_000),
					EffectiveDate: "2026-06-15",
					ActionID:      "tax-stacking",
					Source:        strategySourceCashTaxFeedback,
				},
			},
		})
		if err != nil {
			t.Fatalf("evaluate cash-tax feedback: %v", err)
		}
		vTaxOver, ok := findViolationByCode(taxOut.Violations, StrategyViolationResourceOverallocated)
		if !ok || vTaxOver.ExcessAmount == nil || vTaxOver.ExcessAmount.Cents() != 10_000 {
			t.Fatalf("cash-tax feedback violation = (%+v, %v), want $100.00 deficit", vTaxOver, ok)
		}
		if cto, ok := taxOut.CashFlowSummary.CashTaxOutflow.Value(); !ok || cto.Cents() != 310_000 {
			t.Fatalf("CashFlowSummary.CashTaxOutflow = (%v, %v), want $3,100.00", cto, ok)
		}
	})

	t.Run("HouseholdDeadlinesTroughAndNoActiveMandateDiagnostic", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())

		// Opening cash $10,000.00 with NO HouseholdMandate and an insurance policy
		// renewal premium of $2,000.00 due 2026-07-10 -> troughCash = $8,000.00.
		if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload:     HouseholdEntity{ID: "pat", Kind: HouseholdEntityPerson, DisplayName: "Pat"},
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity: %v", err)
		}
		if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(1_000_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
			EffectiveAt: "2026-01-01",
			Payload: InsurancePolicy{
				ID:              "home-policy-1",
				Kind:            InsurancePolicyHome,
				Carrier:         "Acme Mutual",
				PolicyNumber:    "HO-1001",
				InsuredEntityID: "pat",
				OwnerEntityID:   "pat",
				CoverageAmount:  USDFromCents(50_000_000),
				Deductible:      USDFromCents(100_000),
				AnnualPremium:   USDFromCents(200_000),
				RenewalDate:     "2026-07-10",
			},
		}); err != nil {
			t.Fatalf("SaveInsurancePolicy: %v", err)
		}

		snap := hydrateResourceSnapshotForTest(t, h, "2026-06-15", "", "2026-07")
		if snap.mandatePresent {
			t.Fatalf("mandatePresent = true, want false")
		}
		if tr, ok := snap.troughCash.Value(); !ok || tr.Cents() != 800_000 {
			t.Fatalf("troughCash with HouseholdDeadlines renewal = (%v, %v), want $8,000.00", tr, ok)
		}
		if dep, ok := snap.deployableCash.Value(); !ok || dep.Cents() != 800_000 {
			t.Fatalf("deployableCash without mandate = (%v, %v), want $8,000.00", dep, ok)
		}

		act := testStrategyAction("act-invest", "taxable_investment", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(800_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		out, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-no-mandate", Name: "Exact Trough", ActionIDs: []string{act.ID}},
			ActionByID: map[string]CandidateFinancialAction{act.ID: act},
		})
		if err != nil {
			t.Fatalf("evaluate no-mandate: %v", err)
		}
		if len(out.Violations) != 0 {
			t.Fatalf("violations = %+v, want none", out.Violations)
		}
		if out.MandateCompliance.MandatePresent || !slices.Contains(out.MandateCompliance.Diagnostics, strategyDiagNoActiveMandate) {
			t.Fatalf("MandateCompliance = %+v, want no_active_mandate diagnostic", out.MandateCompliance)
		}
	})

	t.Run("WorkedCase4_MaxSingleStockCrossMultiplicationAndActionDAG", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())

		if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(5_000_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			EffectiveAt: "2026-01-01",
			Payload: HouseholdMandate{
				CashReserveFloor:  USDFromCents(1_000_000),
				CashReserveTarget: USDFromCents(2_000_000),
				AllocationTargets: []MandateAllocationTarget{
					{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
					{AssetClass: "bonds", TargetBps: 4000, BandBps: 500},
				},
				MaxSingleStockBps:           1500, // 15.00%
				MinUmbrellaCoverageRatioBps: 0,
				TaxPriorityOrder:            []string{TaxPriorityEmergencyCash, TaxPriorityTaxableBrokerage},
				AlertMaterialityUSD:         USDFromCents(10_000),
				FamilyPriorities:            []string{"Control single-stock risk"},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate: %v", err)
		}

		// Portfolio = $200,000.00 ($105,000 broad US equity + $15,000 ACME + $80,000 bonds).
		// MaxSingleStockBps = 1500 -> exact max ACME buy = $17,647.05:
		//   (1,500,000 + 1,764,705)*10,000 = 32,647,050,000 <= 1,500*21,764,705 = 32,647,057,500 (feasible)
		//   (1,500,000 + 1,764,706)*10,000 = 32,647,060,000 >  1,500*21,764,706 = 32,647,059,000 (breach)
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "taxable-1",
				Name:        "Taxable Brokerage",
				Owners:      []string{"Pat"},
				Institution: "Fidelity",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(20_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "Total US Stock Index", Value: USDFromCents(10_500_000), AssetClass: "us_equity"},
					{Name: "ACME Corp", Symbol: "ACME", Value: USDFromCents(1_500_000), AssetClass: "us_equity"},
					{Name: "Total Bond Index", Value: USDFromCents(8_000_000), AssetClass: "bonds"},
				},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}

		snap := hydrateResourceSnapshotForTest(t, h, "2026-06-15", "", "2026-07")

		actBuyExact := testStrategyAction("act-buy-exact", "taxable_investment", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(1_764_705), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, []ActionPortfolioDelta{
			{AccountID: "taxable-1", AssetClass: "us_equity", Symbol: "ACME", AmountDelta: USDFromCents(1_764_705)},
		}, nil, nil, nil)
		actBuyBreach := testStrategyAction("act-buy-breach", "taxable_investment", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(1_764_706), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, []ActionPortfolioDelta{
			{AccountID: "taxable-1", AssetClass: "us_equity", Symbol: "ACME", AmountDelta: USDFromCents(1_764_706)},
		}, nil, nil, nil)

		// Exact boundary $17,647.05 -> feasible.
		okOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-acme-ok", Name: "Buy ACME Exact", ActionIDs: []string{actBuyExact.ID}},
			ActionByID: map[string]CandidateFinancialAction{actBuyExact.ID: actBuyExact},
		})
		if err != nil {
			t.Fatalf("evaluate ACME exact: %v", err)
		}
		if len(okOut.Violations) != 0 || okOut.MandateCompliance.BreachesSingleStock {
			t.Fatalf("ACME $17,647.05 violations=%+v mandate=%+v, want feasible with zero single-stock breach", okOut.Violations, okOut.MandateCompliance)
		}

		// Boundary +1 cent ($17,647.06) -> blocking mandate_single_stock_breach ($0.01 excess).
		badOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-acme-breach", Name: "Buy ACME +1c", ActionIDs: []string{actBuyBreach.ID}},
			ActionByID: map[string]CandidateFinancialAction{actBuyBreach.ID: actBuyBreach},
		})
		if err != nil {
			t.Fatalf("evaluate ACME breach: %v", err)
		}
		vStock, ok := findViolationByCode(badOut.Violations, StrategyViolationMandateSingleStockBreach)
		if !ok || vStock.Severity != StrategyViolationSeverityBlocking || vStock.ExcessAmount == nil || vStock.ExcessAmount.Cents() != 1 {
			t.Fatalf("ACME $17,647.06 single-stock violation = (%+v, %v), want $0.01 blocking breach", vStock, ok)
		}
		if !badOut.MandateCompliance.BreachesSingleStock || !slices.Contains(badOut.MandateCompliance.BreachedSymbols, "ACME") {
			t.Fatalf("ACME MandateCompliance = %+v, want BreachesSingleStock with ACME", badOut.MandateCompliance)
		}

		// Action DAG checks:
		// 1) Symmetric mutually_exclusive_actions (only refi-15yr lists refi-30yr).
		actRefi15 := testStrategyAction("act-refi-15yr", "mortgage_refinance", nil, nil, nil, nil, []string{"act-refi-30yr"})
		actRefi30 := testStrategyAction("act-refi-30yr", "mortgage_refinance", nil, nil, nil, nil, nil)
		// 2) Missing dependency.
		actBackdoorConvert := testStrategyAction("act-backdoor-roth-convert", "roth_conversion", nil, nil, nil, []string{"act-nondeductible-ira"}, nil)
		// 3) Dependency cycle (A -> B -> A).
		actCycleA := testStrategyAction("act-cycle-a", "custom", nil, nil, nil, []string{"act-cycle-b"}, nil)
		actCycleB := testStrategyAction("act-cycle-b", "custom", nil, nil, nil, []string{"act-cycle-a"}, nil)

		dagCatalog := map[string]CandidateFinancialAction{
			actRefi15.ID:          actRefi15,
			actRefi30.ID:          actRefi30,
			actBackdoorConvert.ID: actBackdoorConvert,
			actCycleA.ID:          actCycleA,
			actCycleB.ID:          actCycleB,
		}

		mutexOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-mutex", Name: "Conflicting Refis", ActionIDs: []string{actRefi15.ID, actRefi30.ID}},
			ActionByID: dagCatalog,
		})
		if err != nil {
			t.Fatalf("evaluate mutex: %v", err)
		}
		if _, ok := findViolationByCode(mutexOut.Violations, StrategyViolationMutuallyExclusiveActions); !ok {
			t.Fatalf("mutex violations = %+v, want mutually_exclusive_actions", mutexOut.Violations)
		}

		depOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-missing-dep", Name: "Convert Without IRA", ActionIDs: []string{actBackdoorConvert.ID}},
			ActionByID: dagCatalog,
		})
		if err != nil {
			t.Fatalf("evaluate missing dep: %v", err)
		}
		if _, ok := findViolationByCode(depOut.Violations, StrategyViolationMissingActionDependency); !ok {
			t.Fatalf("missing-dep violations = %+v, want missing_action_dependency", depOut.Violations)
		}

		cycleOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-cycle", Name: "Cyclic DAG", ActionIDs: []string{actCycleA.ID, actCycleB.ID}},
			ActionByID: dagCatalog,
		})
		if err != nil {
			t.Fatalf("evaluate cycle: %v", err)
		}
		vCycle, ok := findViolationByCode(cycleOut.Violations, StrategyViolationActionDependencyCycle)
		if !ok || !slices.Equal(vCycle.ActionIDs, []string{"act-cycle-a", "act-cycle-b"}) {
			t.Fatalf("cycle violations = %+v, want action_dependency_cycle on [act-cycle-a act-cycle-b]", cycleOut.Violations)
		}
	})

	t.Run("WorkedCase6a_NarrowAdvisorResourceLimitsDateWindowsAndKindInvariance", func(t *testing.T) {
		// Narrow-scope empty household: zero budget cash, zero mandate, zero baseline plan.
		h := openTestHousehold(t, memory.New())
		snap := hydrateResourceSnapshotForTest(t, h, "2026-08-01", "", "2026-09")

		limits := []StrategyResourceLimit{
			{
				ResourceRef: "account:ira-42",
				MaxDebit:    USDFromCents(500_000),
				Timing:      StrategyTimingUpfront,
				Description: "IRA-42 total liquid cap",
			},
			{
				ResourceRef: "account:ira-42",
				MaxDebit:    USDFromCents(299_999),
				Timing:      StrategyTimingUpfront,
				StartDate:   "2026-07-01",
				EndDate:     "2026-09-30",
				Description: "Q3 advisor disbursement cap",
			},
		}

		actHSAKind := testStrategyAction("act-ira-42", "hsa_contribution", []ActionResourceEffect{
			{ResourceRef: "account:ira-42", Amount: USDFromCents(300_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-08-15"},
		}, nil, nil, nil, nil)
		actCustomKind := actHSAKind
		actCustomKind.Kind = "advisor_custom_allocation"

		outA, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:       CompositeStrategy{ID: "S-6a", Name: "Q3 Transfer", ActionIDs: []string{actHSAKind.ID}},
			ActionByID:     map[string]CandidateFinancialAction{actHSAKind.ID: actHSAKind},
			ResourceLimits: limits,
		})
		if err != nil {
			t.Fatalf("evaluate 6a (hsa kind): %v", err)
		}
		outB, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:       CompositeStrategy{ID: "S-6a", Name: "Q3 Transfer", ActionIDs: []string{actCustomKind.ID}},
			ActionByID:     map[string]CandidateFinancialAction{actCustomKind.ID: actCustomKind},
			ResourceLimits: limits,
		})
		if err != nil {
			t.Fatalf("evaluate 6a (custom kind): %v", err)
		}

		// INV-0009-01: changing action.Kind alone MUST produce byte-for-byte identical output.
		if !reflect.DeepEqual(outA, outB) {
			t.Fatalf("kind-invariance violated:\n  hsa_contribution=%+v\n  advisor_custom_allocation=%+v", outA, outB)
		}
		if len(outA.MissingInputs) != 0 {
			t.Fatalf("narrow advisor missingInputs = %v, want empty (no household-cash requirement)", outA.MissingInputs)
		}
		vCap, ok := findViolationByCode(outA.Violations, StrategyViolationResourceOverallocated)
		if !ok || vCap.ResourceRef != "account:ira-42" || vCap.ExcessAmount == nil || vCap.ExcessAmount.Cents() != 1 {
			t.Fatalf("Q3 resourceLimit violation = (%+v, %v), want $0.01 breach on account:ira-42", vCap, ok)
		}

		// Moving effectiveDate to 2026-10-01 (outside Q3 window, still <= $5,000 total cap) flips to feasible.
		actQ4 := actCustomKind
		actQ4.ResourceEffects = []ActionResourceEffect{
			{ResourceRef: "account:ira-42", Amount: USDFromCents(300_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-10-01"},
		}
		outQ4, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:       CompositeStrategy{ID: "S-6a-q4", Name: "Q4 Transfer", ActionIDs: []string{actQ4.ID}},
			ActionByID:     map[string]CandidateFinancialAction{actQ4.ID: actQ4},
			ResourceLimits: limits,
		})
		if err != nil {
			t.Fatalf("evaluate 6a Q4: %v", err)
		}
		if len(outQ4.Violations) != 0 {
			t.Fatalf("Q4 violations = %+v, want none (outside Q3 cap window)", outQ4.Violations)
		}
	})

	t.Run("MonthlySavingsCapacityEnforcementAndMissingInputNonFabrication", func(t *testing.T) {
		ctx := t.Context()

		// Case A: Household WITHOUT BaselineFinancialPlan -> monthly savings capacity unknown -> missingInputs, never fabricated.
		emptyH := openTestHousehold(t, memory.New())
		emptySnap := hydrateResourceSnapshotForTest(t, emptyH, "2026-06-15", "", "2026-07")
		actMonthly := testStrategyAction("act-monthly-save", "retirement_401k_contribution", []ActionResourceEffect{
			{ResourceRef: StrategyResourceMonthlySavingsCapacity, Amount: USDFromCents(100_000), Timing: StrategyTimingMonthly, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		unknownOut, err := evaluateStrategyResourceConstraints(emptySnap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-unknown-cap", Name: "Monthly Save", ActionIDs: []string{actMonthly.ID}},
			ActionByID: map[string]CandidateFinancialAction{actMonthly.ID: actMonthly},
		})
		if err != nil {
			t.Fatalf("evaluate unknown monthly capacity: %v", err)
		}
		if !slices.Contains(unknownOut.MissingInputs, strategyMissingMonthlySavingsCap) {
			t.Fatalf("missingInputs = %v, want monthly_savings_capacity", unknownOut.MissingInputs)
		}
		if len(unknownOut.Violations) != 0 {
			t.Fatalf("unknown monthly capacity should not fabricate $0 cap violation; got %+v", unknownOut.Violations)
		}

		// Case B: Household WITH BaselineFinancialPlan declaring $1,000.00 monthly savings capacity.
		h := openTestHousehold(t, memory.New())
		capUSD := USDFromCents(100_000)
		if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
			EffectiveAt: "2026-01-01",
			Payload: BaselineFinancialPlan{
				ID:     BaselinePlanDefaultID,
				Name:   "2026 Baseline",
				Status: BaselinePlanStatusActive,
				Bindings: BaselineObservationBindings{
					BudgetCashMode: BaselineBudgetCashModeNone,
					IncomeSource:   BaselineCashFlowSourceAssumptionOnly,
					ExpenseSource:  BaselineCashFlowSourceAssumptionOnly,
				},
				Assumptions: BaselinePlanAssumptions{
					HorizonMonths:                 120,
					AssumedMonthlySavingsCapacity: &capUSD,
					AssumptionsReviewedAt:         "2026-06-01",
				},
			},
		}); err != nil {
			t.Fatalf("SaveBaselinePlan: %v", err)
		}
		snap := hydrateResourceSnapshotForTest(t, h, "2026-06-15", BaselinePlanDefaultID, "2026-07")

		// Exact $1,000.00/mo -> feasible.
		okOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-cap-ok", Name: "Exact Cap", ActionIDs: []string{actMonthly.ID}},
			ActionByID: map[string]CandidateFinancialAction{actMonthly.ID: actMonthly},
		})
		if err != nil {
			t.Fatalf("evaluate exact monthly cap: %v", err)
		}
		if len(okOut.Violations) != 0 || len(okOut.MissingInputs) != 0 {
			t.Fatalf("exact cap violations=%+v missing=%v, want empty", okOut.Violations, okOut.MissingInputs)
		}

		// $1,000.01/mo -> blocking monthly_savings_capacity_exceeded ($0.01 excess).
		actMonthlyOver := testStrategyAction("act-monthly-over", "debt_extra_payment", []ActionResourceEffect{
			{ResourceRef: StrategyResourceMonthlySavingsCapacity, Amount: USDFromCents(100_001), Timing: StrategyTimingMonthly, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		overOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-cap-over", Name: "Over Cap", ActionIDs: []string{actMonthlyOver.ID}},
			ActionByID: map[string]CandidateFinancialAction{actMonthlyOver.ID: actMonthlyOver},
		})
		if err != nil {
			t.Fatalf("evaluate over monthly cap: %v", err)
		}
		vCap, ok := findViolationByCode(overOut.Violations, StrategyViolationMonthlySavingsCapacity)
		if !ok || vCap.ExcessAmount == nil || vCap.ExcessAmount.Cents() != 1 {
			t.Fatalf("monthly cap violation = (%+v, %v), want $0.01 excess", vCap, ok)
		}

		// Case C: Negative baseline monthly savings capacity (-$250/mo) allows a
		// cash-flow-improving monthly credit (+$100/mo) while blocking a net debit.
		negH := openTestHousehold(t, memory.New())
		negCapUSD := USDFromCents(-25_000)
		if _, err := negH.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
			EffectiveAt: "2026-01-01",
			Payload: BaselineFinancialPlan{
				ID:     BaselinePlanDefaultID,
				Name:   "2026 Deficit Baseline",
				Status: BaselinePlanStatusActive,
				Bindings: BaselineObservationBindings{
					BudgetCashMode: BaselineBudgetCashModeNone,
					IncomeSource:   BaselineCashFlowSourceAssumptionOnly,
					ExpenseSource:  BaselineCashFlowSourceAssumptionOnly,
				},
				Assumptions: BaselinePlanAssumptions{
					HorizonMonths:                 120,
					AssumedMonthlySavingsCapacity: &negCapUSD,
					AssumptionsReviewedAt:         "2026-06-01",
				},
			},
		}); err != nil {
			t.Fatalf("SaveBaselinePlan(negative): %v", err)
		}
		negSnap := hydrateResourceSnapshotForTest(t, negH, "2026-06-15", BaselinePlanDefaultID, "2026-07")
		actCredit := testStrategyAction("act-monthly-credit", "expense_reduction", []ActionResourceEffect{
			{ResourceRef: StrategyResourceMonthlySavingsCapacity, Amount: USDFromCents(10_000), Timing: StrategyTimingMonthly, Direction: StrategyDirectionCredit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		creditOut, err := evaluateStrategyResourceConstraints(negSnap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-neg-credit", Name: "Reduce Monthly Spend", ActionIDs: []string{actCredit.ID}},
			ActionByID: map[string]CandidateFinancialAction{actCredit.ID: actCredit},
		})
		if err != nil {
			t.Fatalf("evaluate negative-cap credit: %v", err)
		}
		if len(creditOut.Violations) != 0 {
			t.Fatalf("cash-flow-improving credit should not trigger monthly_savings_capacity_exceeded; got %+v", creditOut.Violations)
		}
	})

	t.Run("LoanPrincipalOverpaymentAndUnknownLoanMissingInput", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())
		if _, err := h.SaveLenderLoan(ctx, LenderLoan{
			ID:        "auto-loan",
			Date:      "2026-01-01",
			Principal: USDFromCents(500_000), // $5,000.00
		}); err != nil {
			t.Fatalf("SaveLenderLoan: %v", err)
		}

		snap := hydrateResourceSnapshotForTest(t, h, "2026-06-15", "", "2026-07")

		// Exact $5,000.00 payoff -> feasible.
		actPayoff := testStrategyAction("act-payoff", "debt_extra_payment", []ActionResourceEffect{
			{ResourceRef: "loan-principal:auto-loan", Amount: USDFromCents(500_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		okOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-loan-ok", Name: "Exact Payoff", ActionIDs: []string{actPayoff.ID}},
			ActionByID: map[string]CandidateFinancialAction{actPayoff.ID: actPayoff},
		})
		if err != nil {
			t.Fatalf("evaluate exact loan payoff: %v", err)
		}
		if len(okOut.Violations) != 0 {
			t.Fatalf("exact payoff violations = %+v, want none", okOut.Violations)
		}

		// $5,000.01 -> blocking resource_overallocated AND debt_overpayment ($0.01 excess).
		actOverpay := testStrategyAction("act-overpay", "custom_action", []ActionResourceEffect{
			{ResourceRef: "loan-principal:auto-loan", Amount: USDFromCents(500_001), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		overOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-loan-over", Name: "Overpay Loan", ActionIDs: []string{actOverpay.ID}},
			ActionByID: map[string]CandidateFinancialAction{actOverpay.ID: actOverpay},
		})
		if err != nil {
			t.Fatalf("evaluate loan overpay: %v", err)
		}
		if v, ok := findViolationByCode(overOut.Violations, StrategyViolationResourceOverallocated); !ok || v.ExcessAmount == nil || v.ExcessAmount.Cents() != 1 {
			t.Fatalf("loan resource_overallocated = (%+v, %v), want $0.01 excess", v, ok)
		}
		if v, ok := findViolationByCode(overOut.Violations, StrategyViolationDebtOverpayment); !ok || v.ExcessAmount == nil || v.ExcessAmount.Cents() != 1 {
			t.Fatalf("loan debt_overpayment = (%+v, %v), want $0.01 excess", v, ok)
		}

		// Unknown loan -> missingInputs: ["loan_principal:missing-loan"].
		actMissingLoan := testStrategyAction("act-unknown-loan", "custom_action", []ActionResourceEffect{
			{ResourceRef: "loan-principal:missing-loan", Amount: USDFromCents(100_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, nil, nil, nil)
		missOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-loan-missing", Name: "Unknown Loan", ActionIDs: []string{actMissingLoan.ID}},
			ActionByID: map[string]CandidateFinancialAction{actMissingLoan.ID: actMissingLoan},
		})
		if err != nil {
			t.Fatalf("evaluate missing loan: %v", err)
		}
		if !slices.Contains(missOut.MissingInputs, "loan_principal:missing-loan") {
			t.Fatalf("missingInputs = %v, want loan_principal:missing-loan", missOut.MissingInputs)
		}
	})

	t.Run("AllocationBandSeverityModes", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())

		// Mandate: 60% us_equity (±5%, i.e., [55%, 65%]), 40% bonds (±5%, i.e., [35%, 45%]).
		if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			EffectiveAt: "2026-01-01",
			Payload: HouseholdMandate{
				CashReserveFloor:  USDFromCents(0),
				CashReserveTarget: USDFromCents(0),
				AllocationTargets: []MandateAllocationTarget{
					{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
					{AssetClass: "bonds", TargetBps: 4000, BandBps: 500},
				},
				MaxSingleStockBps:           10000,
				MinUmbrellaCoverageRatioBps: 0,
				TaxPriorityOrder:            []string{TaxPriorityTaxableBrokerage},
				AlertMaterialityUSD:         USDFromCents(10_000),
				FamilyPriorities:            []string{"Rebalance bands"},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate: %v", err)
		}

		// Baseline already breaching: $70,000 us_equity (70%) + $30,000 bonds (30%) = $100,000.
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "taxable-alloc",
				Name:        "Taxable",
				Owners:      []string{"Pat"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Equity", Value: USDFromCents(7_000_000), AssetClass: "us_equity"},
					{Name: "Bonds", Value: USDFromCents(3_000_000), AssetClass: "bonds"},
				},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}

		snap := hydrateResourceSnapshotForTest(t, h, "2026-06-15", "", "2026-07")

		// Action 1 worsens drift: adds $10,000 us_equity -> 80/110 = 72.73% (worse than 70%).
		actWorsen := testStrategyAction("act-worsen", "taxable_investment", nil, []ActionPortfolioDelta{
			{AccountID: "taxable-alloc", AssetClass: "us_equity", AmountDelta: USDFromCents(1_000_000)},
		}, nil, nil, nil)
		// Action 2 improves drift (but stays outside 65% band): adds $5,000 bonds -> 70/105 = 66.67% (better than 70%).
		actImprove := testStrategyAction("act-improve", "portfolio_rebalance", nil, []ActionPortfolioDelta{
			{AccountID: "taxable-alloc", AssetClass: "bonds", AmountDelta: USDFromCents(500_000)},
		}, nil, nil, nil)

		catalog := map[string]CandidateFinancialAction{
			actWorsen.ID:  actWorsen,
			actImprove.ID: actImprove,
		}

		// Default (blocking_on_worsen): worsening blocks, improving warns only!
		worsenDefault, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-worsen", Name: "Worsen Drift", ActionIDs: []string{actWorsen.ID}},
			ActionByID: catalog,
		})
		if err != nil {
			t.Fatalf("evaluate worsen default: %v", err)
		}
		if _, ok := findViolationByCode(worsenDefault.Violations, StrategyViolationMandateAllocationBandBreach); !ok {
			t.Fatalf("blocking_on_worsen worsen violations = %+v, want blocking mandate_allocation_band_breach", worsenDefault.Violations)
		}
		if worsenDefault.MandateCompliance.AllocationBandBreachSeverity != StrategyAllocationBreachBlockingOnWorsen {
			t.Fatalf("default severity = %q, want blocking_on_worsen", worsenDefault.MandateCompliance.AllocationBandBreachSeverity)
		}

		improveDefault, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-improve", Name: "Improve Drift", ActionIDs: []string{actImprove.ID}},
			ActionByID: catalog,
		})
		if err != nil {
			t.Fatalf("evaluate improve default: %v", err)
		}
		if len(improveDefault.Violations) != 0 {
			t.Fatalf("blocking_on_worsen improving trade should not block; got violations = %+v", improveDefault.Violations)
		}
		if _, ok := findViolationByCode(improveDefault.Warnings, StrategyViolationMandateAllocationBandBreach); !ok {
			t.Fatalf("blocking_on_worsen improving trade warnings = %+v, want warning mandate_allocation_band_breach", improveDefault.Warnings)
		}

		// warning_only: even worsening drift is warning-only!
		worsenWarnOnly, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:                     CompositeStrategy{ID: "S-worsen-warn", Name: "Worsen Warn Only", ActionIDs: []string{actWorsen.ID}},
			ActionByID:                   catalog,
			AllocationBandBreachSeverity: StrategyAllocationBreachWarningOnly,
		})
		if err != nil {
			t.Fatalf("evaluate worsen warning_only: %v", err)
		}
		if len(worsenWarnOnly.Violations) != 0 {
			t.Fatalf("warning_only should never block; got violations = %+v", worsenWarnOnly.Violations)
		}
		if _, ok := findViolationByCode(worsenWarnOnly.Warnings, StrategyViolationMandateAllocationBandBreach); !ok {
			t.Fatalf("warning_only warnings = %+v, want mandate_allocation_band_breach", worsenWarnOnly.Warnings)
		}

		// always_blocking: even improving trade still outside band blocks!
		improveAlwaysBlock, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:                     CompositeStrategy{ID: "S-improve-block", Name: "Improve Always Blocking", ActionIDs: []string{actImprove.ID}},
			ActionByID:                   catalog,
			AllocationBandBreachSeverity: StrategyAllocationBreachAlwaysBlocking,
		})
		if err != nil {
			t.Fatalf("evaluate improve always_blocking: %v", err)
		}
		if _, ok := findViolationByCode(improveAlwaysBlock.Violations, StrategyViolationMandateAllocationBandBreach); !ok {
			t.Fatalf("always_blocking improving trade violations = %+v, want blocking mandate_allocation_band_breach", improveAlwaysBlock.Violations)
		}

		// In-band baseline (60% us_equity / 40% bonds) -> new breach ($20,000 us_equity buy -> 66.67% > 65%)
		// blocks under default blocking_on_worsen and warns under warning_only.
		inBandH := openTestHousehold(t, memory.New())
		if _, err := inBandH.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			EffectiveAt: "2026-01-01",
			Payload: HouseholdMandate{
				AllocationTargets: []MandateAllocationTarget{
					{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
					{AssetClass: "bonds", TargetBps: 4000, BandBps: 500},
				},
				MaxSingleStockBps: 10000,
				TaxPriorityOrder:  []string{TaxPriorityTaxableBrokerage},
				FamilyPriorities:  []string{"Stay in band"},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate(inBand): %v", err)
		}
		if _, err := inBandH.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "taxable-inband",
				Name:        "Taxable",
				Owners:      []string{"Pat"},
				Institution: "Vanguard",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(10_000_000)),
				Holdings: []InvestmentHolding{
					{Name: "US Equity", Value: USDFromCents(6_000_000), AssetClass: "us_equity"},
					{Name: "Bonds", Value: USDFromCents(4_000_000), AssetClass: "bonds"},
				},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount(inBand): %v", err)
		}
		inBandSnap := hydrateResourceSnapshotForTest(t, inBandH, "2026-06-15", "", "2026-07")
		actNewBreach := testStrategyAction("act-new-breach", "taxable_investment", nil, []ActionPortfolioDelta{
			{AccountID: "taxable-inband", AssetClass: "us_equity", AmountDelta: USDFromCents(2_000_000)},
		}, nil, nil, nil)
		newBreachDefault, err := evaluateStrategyResourceConstraints(inBandSnap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-new-breach", Name: "Create New Breach", ActionIDs: []string{actNewBreach.ID}},
			ActionByID: map[string]CandidateFinancialAction{actNewBreach.ID: actNewBreach},
		})
		if err != nil {
			t.Fatalf("evaluate new breach default: %v", err)
		}
		if _, ok := findViolationByCode(newBreachDefault.Violations, StrategyViolationMandateAllocationBandBreach); !ok {
			t.Fatalf("in-band -> new breach under blocking_on_worsen violations = %+v, want blocking breach", newBreachDefault.Violations)
		}
	})

	t.Run("C10GoalPriorityInversionAndGoalCompoundingReuse", func(t *testing.T) {
		ctx := t.Context()
		h := openTestHousehold(t, memory.New())

		// Seed opening cash ($20,000), baseline plan, an essential goal ($10,000 target in 12 months, $0 funded -> $10,000 shortfall),
		// and a discretionary/aspirational goal ($5,000 target in 12 months, $0 funded -> $5,000 shortfall).
		if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(2_000_000), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		retBps := 600 // 6.00% annual return
		zeroUSD := USDFromCents(0)
		if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
			EffectiveAt: "2026-01-01",
			Payload: HouseholdGoal{
				ID:                "goal-essential-reserve",
				Name:              "Essential Emergency Reserve",
				Category:          GoalCategoryEmergencyReserve,
				Priority:          GoalPriorityEssential,
				PriorityRank:      1,
				Status:            GoalStatusActive,
				Cadence:           GoalCadenceOneTime,
				TargetDate:        "2027-06-15",
				TargetAmountBasis: GoalTargetBasisNominal,
				TargetAmount:      KnownBalance(USDFromCents(1_000_000)), // $10,000.00
				Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
				FundingSources: []GoalFundingSource{
					{SourceKind: GoalFundingSourceDedicatedCashOverride, SourceRef: "manual-ess", AllocationBps: 10000, ExpectedAnnualReturnBps: &retBps, OverrideBalance: &zeroUSD},
				},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdGoal(essential): %v", err)
		}
		if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
			EffectiveAt: "2026-01-01",
			Payload: HouseholdGoal{
				ID:                "goal-discretionary-boat",
				Name:              "Discretionary Boat Fund",
				Category:          GoalCategoryDiscretionary,
				Priority:          GoalPriorityAspirational,
				PriorityRank:      2,
				Status:            GoalStatusActive,
				Cadence:           GoalCadenceOneTime,
				TargetDate:        "2027-06-15",
				TargetAmountBasis: GoalTargetBasisNominal,
				TargetAmount:      KnownBalance(USDFromCents(500_000)), // $5,000.00
				Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityDiscretionary, TimingFlexibility: GoalTimingFlexibilityFlexibleMonths, MaxDelayMonths: 24},
				FundingSources: []GoalFundingSource{
					{SourceKind: GoalFundingSourceDedicatedCashOverride, SourceRef: "manual-disc", AllocationBps: 10000, ExpectedAnnualReturnBps: &retBps, OverrideBalance: &zeroUSD},
				},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdGoal(discretionary): %v", err)
		}

		capUSD := USDFromCents(200_000)
		if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
			EffectiveAt: "2026-01-01",
			Payload: BaselineFinancialPlan{
				ID:     BaselinePlanDefaultID,
				Name:   "2026 Baseline",
				Status: BaselinePlanStatusActive,
				Bindings: BaselineObservationBindings{
					BudgetCashMode:     BaselineBudgetCashModeLive,
					BindAllActiveGoals: true,
					IncomeSource:       BaselineCashFlowSourceAssumptionOnly,
					ExpenseSource:      BaselineCashFlowSourceAssumptionOnly,
				},
				Assumptions: BaselinePlanAssumptions{
					HorizonMonths:                 120,
					AssumedMonthlySavingsCapacity: &capUSD,
					AssumptionsReviewedAt:         "2026-06-01",
				},
			},
		}); err != nil {
			t.Fatalf("SaveBaselinePlan: %v", err)
		}

		snap := hydrateResourceSnapshotForTest(t, h, "2026-06-15", BaselinePlanDefaultID, "2026-07")

		// Strategy A: funds ONLY the discretionary goal with $3,000 upfront cash while essential goal stays $10,000 short.
		actFundDiscretionary := testStrategyAction("act-fund-boat", "custom_goal_funding", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(300_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, []string{"goal-discretionary-boat"}, nil, nil)

		invOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-invert", Name: "Fund Boat First", ActionIDs: []string{actFundDiscretionary.ID}},
			ActionByID: map[string]CandidateFinancialAction{actFundDiscretionary.ID: actFundDiscretionary},
		})
		if err != nil {
			t.Fatalf("evaluate priority inversion: %v", err)
		}
		if len(invOut.Violations) != 0 {
			t.Fatalf("priority inversion is a warning, not blocking; got violations = %+v", invOut.Violations)
		}
		wInv, ok := findViolationByCode(invOut.Warnings, StrategyViolationGoalPriorityInversion)
		if !ok || wInv.Severity != StrategyViolationSeverityWarning {
			t.Fatalf("warnings = %+v, want goal_priority_inversion warning", invOut.Warnings)
		}

		// Verify exact compounding reuse via ProjectOneTimeGoal: $3,000.00 compounded 12 months at 600 bps.
		expectedBoatProj, err := ProjectOneTimeGoal([]GoalCompoundingSource{{OpeningBalance: USDFromCents(300_000), AnnualReturnBps: 600}}, 12)
		if err != nil {
			t.Fatalf("ProjectOneTimeGoal: %v", err)
		}
		var foundBoat bool
		for _, gi := range invOut.GoalImpacts {
			if gi.GoalID == "goal-discretionary-boat" {
				foundBoat = true
				if !gi.PriorityInversion {
					t.Fatalf("boat GoalImpactSummary.PriorityInversion = false, want true")
				}
				if fd, ok := gi.FundedDelta.Value(); !ok || fd.Cents() != expectedBoatProj.ProjectedFunded.Cents() {
					t.Fatalf("boat FundedDelta = (%v, %v), want exact goal_compounding %s", fd, ok, expectedBoatProj.ProjectedFunded.String())
				}
			}
		}
		if !foundBoat {
			t.Fatalf("missing goal-discretionary-boat in GoalImpacts: %+v", invOut.GoalImpacts)
		}

		// Strategy B: closes essential goal ($10,000 upfront) AND funds discretionary goal ($3,000) -> NO priority inversion!
		// Include a paired loan-principal:* debit on the essential action to prove it is never double-counted toward goal funding.
		actFundEssential := testStrategyAction("act-fund-essential", "completely_unrelated_label", []ActionResourceEffect{
			{ResourceRef: StrategyResourceHouseholdCash, Amount: USDFromCents(1_000_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
			{ResourceRef: "loan-principal:not-a-second-cash-pool", Amount: USDFromCents(1_000_000), Timing: StrategyTimingUpfront, Direction: StrategyDirectionDebit, EffectiveDate: "2026-06-15"},
		}, nil, []string{"goal-essential-reserve"}, nil, nil)
		cleanOut, err := evaluateStrategyResourceConstraints(snap, strategyResourceEvalInput{
			Strategy:   CompositeStrategy{ID: "S-clean", Name: "Essential + Boat", ActionIDs: []string{actFundEssential.ID, actFundDiscretionary.ID}},
			ActionByID: map[string]CandidateFinancialAction{actFundEssential.ID: actFundEssential, actFundDiscretionary.ID: actFundDiscretionary},
		})
		if err != nil {
			t.Fatalf("evaluate essential+discretionary: %v", err)
		}
		if _, ok := findViolationByCode(cleanOut.Warnings, StrategyViolationGoalPriorityInversion); ok {
			t.Fatalf("essential goal fully closed should not emit goal_priority_inversion; got warnings = %+v", cleanOut.Warnings)
		}
		expectedEssProj, err := ProjectOneTimeGoal([]GoalCompoundingSource{{OpeningBalance: USDFromCents(1_000_000), AnnualReturnBps: 600}}, 12)
		if err != nil {
			t.Fatalf("ProjectOneTimeGoal(essential): %v", err)
		}
		for _, gi := range cleanOut.GoalImpacts {
			if gi.GoalID == "goal-essential-reserve" {
				if fd, ok := gi.FundedDelta.Value(); !ok || fd.Cents() != expectedEssProj.ProjectedFunded.Cents() {
					t.Fatalf("essential FundedDelta = (%v, %v), want exact single-counted %s", fd, ok, expectedEssProj.ProjectedFunded.String())
				}
			}
		}
	})
}

// Keep context import referenced cleanly for helper compilation.
var _ = context.Background
