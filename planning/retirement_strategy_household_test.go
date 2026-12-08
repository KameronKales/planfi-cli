package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/planning"
)

func rshIntPtr(v int) *int                    { return &v }
func rshInt64PlanPtr(v int) *planning.Integer { i := planning.Integer(v); return &i }
func rshFloatPtr(v float64) *float64          { return &v }
func rshStrPtr(v string) *string              { return &v }
func rshUSDPtr(cents int64) *planning.USD {
	u := planning.USDFromCents(cents)
	return &u
}

func openRetirementHouseholdBackend(t *testing.T, backend string) *planning.Household {
	t.Helper()
	ctx := context.Background()
	var (
		h   *planning.Household
		err error
	)
	if backend == "memory" {
		h, err = planning.WithStore(memory.New())
	} else {
		requireSQLite(t)
		h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "retirement-strategy.sqlite"))
	}
	if err != nil {
		t.Fatalf("open %s household: %v", backend, err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func assertRSHHasIssue(t *testing.T, issues []planning.RetirementStrategyIssue, wantCode, wantPointer string) {
	t.Helper()
	for _, iss := range issues {
		if iss.Code == wantCode && iss.Pointer == wantPointer {
			return
		}
	}
	t.Fatalf("expected issue (code=%q, pointer=%q), got %+v", wantCode, wantPointer, issues)
}

func case3SavedPlan() planning.Plan {
	freeze := planning.HouseholdRMDMedicareSurchargesFutureTableKindFreeze2027
	return planning.Plan{
		Age:                rshFloatPtr(65),
		RetirementAge:      rshFloatPtr(65),
		LifeExpectancy:     rshFloatPtr(95),
		Years:              20,
		DesiredAnnualSpend: rshUSDPtr(8000000),
		InflationRate:      rshFloatPtr(0.025),
		Cash: &planning.Cash{
			InitialValue:           planning.USDFromCents(0),
			AnnualAppreciationRate: 0,
		},
		Stocks: planning.Stocks{
			InitialValue:           planning.USDFromCents(30000000),
			AnnualAppreciationRate: 0.06,
		},
		HouseholdRMD: &planning.HouseholdRMD{
			FirstCalendarYear:   2026,
			FilingStatus:        planning.FilingStatusMarriedJoint,
			OtherOrdinaryIncome: planning.USDFromCents(0),
			SeniorDeductions: &planning.SeniorDeductions{
				TaxpayerBirthDates: []string{"1961-01-15", "1961-01-15"},
			},
			Accounts: []planning.HouseholdIRA{
				{
					ID:                   rshStrPtr("spouse_a_ira"),
					OwnerID:              rshStrPtr("spouse_a"),
					BirthYear:            1961,
					PriorDecemberBalance: planning.USDFromCents(60000000),
					AnnualReturn:         0.06,
				},
				{
					ID:                   rshStrPtr("spouse_b_ira"),
					OwnerID:              rshStrPtr("spouse_b"),
					BirthYear:            1961,
					PriorDecemberBalance: planning.USDFromCents(60000000),
					AnnualReturn:         0.06,
				},
			},
			RothAccounts: []planning.HouseholdRothIRA{
				{
					ID:             "spouse_a_roth",
					OwnerID:        "spouse_a",
					OpeningBalance: planning.USDFromCents(6000000),
					AnnualReturn:   0.06,
				},
				{
					ID:             "spouse_b_roth",
					OwnerID:        "spouse_b",
					OpeningBalance: planning.USDFromCents(4000000),
					AnnualReturn:   0.06,
				},
			},
			MedicareSurcharges: &planning.MedicareSurchargePolicy{
				People: []planning.MedicareBeneficiary{
					{
						PersonID: "spouse_a",
						PartB:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2045-12"},
						PartD:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2045-12"},
					},
					{
						PersonID: "spouse_b",
						PartB:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2045-12"},
						PartD:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2045-12"},
					},
					{
						// Unenrolled person must be ignored.
						PersonID: "dependent_none",
					},
				},
				HistoricalIncome: []planning.MedicareHistoricalIncome{
					{IncomeYear: 2024, MAGI: planning.USDFromCents(10000000), FilingStatus: planning.FilingStatusMarriedJoint},
					{IncomeYear: 2025, MAGI: planning.USDFromCents(10000000), FilingStatus: planning.FilingStatusMarriedJoint},
				},
				FutureTable: &freeze,
			},
		},
		SocialSecurity: []planning.SocialSecurity{
			{
				Name:          rshStrPtr("household_ss"),
				MonthlyAmount: planning.USDFromCents(500000), // $60,000/yr
				StartAge:      70,
				BirthYear:     rshInt64PlanPtr(1961),
			},
		},
	}
}

func singleBudgetCashPlan() planning.Plan {
	return planning.Plan{
		Age:                rshFloatPtr(68),
		RetirementAge:      rshFloatPtr(68),
		LifeExpectancy:     rshFloatPtr(90),
		Years:              1,
		DesiredAnnualSpend: rshUSDPtr(6000000),
		InflationRate:      rshFloatPtr(0),
		Cash: &planning.Cash{
			InitialValue:           planning.USDFromCents(1000000), // $10,000.00
			AnnualAppreciationRate: 0,
		},
		Stocks: planning.Stocks{
			InitialValue:           planning.USDFromCents(20000000), // $200,000.00
			AnnualAppreciationRate: 0,
		},
		HouseholdRMD: &planning.HouseholdRMD{
			FirstCalendarYear:   2026,
			FilingStatus:        planning.FilingStatusSingle,
			OtherOrdinaryIncome: planning.USDFromCents(0),
			SeniorDeductions: &planning.SeniorDeductions{
				TaxpayerBirthDates: []string{"1958-06-15"},
			},
			Accounts: []planning.HouseholdIRA{
				{
					BirthYear:            1958,
					PriorDecemberBalance: planning.USDFromCents(40000000),
					AnnualReturn:         0,
				},
			},
			RothAccounts: []planning.HouseholdRothIRA{
				{
					ID:             "roth",
					OwnerID:        "Alex",
					OpeningBalance: planning.USDFromCents(10000000),
					AnnualReturn:   0,
				},
			},
		},
	}
}

func TestHouseholdCompareRetirementStrategy(t *testing.T) {
	ctx := context.Background()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openRetirementHouseholdBackend(t, backend)

			// 1. Saved 20-year MFJ scenario (PRD Case 3): verify exact cent parity with standalone inline engine
			// and verify zero store mutations / revision bumps.
			case3Info, err := h.CreateScenario(ctx, "retire-case3", case3SavedPlan())
			if err != nil {
				t.Fatalf("CreateScenario(retire-case3): %v", err)
			}
			strategies := []planning.RetirementStrategyConfig{
				{ID: "baseline", Name: "Taxable-first (no conversions)", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst},
				{
					ID:              "roth_22_irmaa_safe",
					Name:            "Taxable-first + 22% Roth ladder (IRMAA Tier 1 cap)",
					WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst,
					RothConversion: &planning.RetirementStrategyRothConfig{
						TargetBracketRateBps: rshIntPtr(2200),
						AvoidIRMAATier:       1,
						ConversionTaxSource:  planning.RetirementConversionTaxOutside,
					},
				},
				{
					ID:              "roth_24_unguarded",
					Name:            "Taxable-first + 24% Roth ladder (unguarded)",
					WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst,
					RothConversion: &planning.RetirementStrategyRothConfig{
						TargetBracketRateBps: rshIntPtr(2400),
						ConversionTaxSource:  planning.RetirementConversionTaxOutside,
					},
				},
			}

			savedRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:     "retire-case3",
				TaxableBasis: rshUSDPtr(21000000),
				Strategies:   strategies,
			})
			if err != nil {
				t.Fatalf("Household.CompareRetirementStrategy(retire-case3): %v", err)
			}
			if savedRes.Status != "complete" {
				t.Fatalf("status = %q, want complete (issues=%+v)", savedRes.Status, savedRes.Issues)
			}
			if savedRes.FirstCalendarYear != 2026 || savedRes.Years != 20 {
				t.Fatalf("horizon = %d/%d, want 2026/20", savedRes.FirstCalendarYear, savedRes.Years)
			}
			if len(savedRes.Strategies) != 3 {
				t.Fatalf("strategies count = %d, want 3", len(savedRes.Strategies))
			}

			// Check PRD Case 3 exact cent expectations.
			if got := savedRes.Strategies[0].Summary.EndingAfterTaxWealth.Cents(); got != 263448697 {
				t.Errorf("baseline endingAfterTaxWealth = %s, want 2634486.97", savedRes.Strategies[0].Summary.EndingAfterTaxWealth)
			}
			if got := savedRes.Strategies[1].Summary.EndingAfterTaxWealth.Cents(); got != 278395176 {
				t.Errorf("roth_22_irmaa_safe endingAfterTaxWealth = %s, want 2783951.76", savedRes.Strategies[1].Summary.EndingAfterTaxWealth)
			}
			if got := savedRes.Strategies[1].DeltaVsBaseline.EndingAfterTaxWealth.Cents(); got != 14946479 {
				t.Errorf("roth_22_irmaa_safe delta = %s, want 149464.79", savedRes.Strategies[1].DeltaVsBaseline.EndingAfterTaxWealth)
			}
			if got := savedRes.Strategies[2].Summary.TotalIRMAASurcharge.Cents(); got != 1978392 {
				t.Errorf("roth_24_unguarded totalIrmaaSurcharge = %s, want 19783.92", savedRes.Strategies[2].Summary.TotalIRMAASurcharge)
			}

			// Verify byte-for-byte JSON parity against standalone inline CompareRetirementStrategy.
			inlineRes, err := planning.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				FirstCalendarYear: rshIntPtr(2026),
				Years:             rshIntPtr(20),
				InflationBps:      rshIntPtr(250),
				PriorMAGI: []planning.RetirementStrategyPriorMAGI{
					{IncomeYear: 2024, MAGI: planning.USDFromCents(10000000)},
					{IncomeYear: 2025, MAGI: planning.USDFromCents(10000000)},
				},
				Household: &planning.RetirementStrategyHousehold{
					FilingStatus:       "married_joint",
					TaxpayerBirthDates: []string{"1961-01-15", "1961-01-15"},
					BaseAnnualSpending: planning.USDFromCents(8000000),
					Cash:               rshUSDPtr(0),
					Taxable:            rshUSDPtr(30000000),
					TaxableBasis:       rshUSDPtr(21000000),
					TaxableReturnBps:   600,
					PretaxAccounts: []planning.RetirementStrategyPretaxAccount{
						{ID: "spouse_a_ira", BirthYear: 1961, PriorDecemberBalance: planning.USDFromCents(60000000), AnnualReturnBps: 600},
						{ID: "spouse_b_ira", BirthYear: 1961, PriorDecemberBalance: planning.USDFromCents(60000000), AnnualReturnBps: 600},
					},
					Roth:          rshUSDPtr(10000000),
					RothReturnBps: 600,
					SocialSecurity: []planning.RetirementStrategySocialSecurity{
						{ID: "household_ss", AnnualBenefit: rshUSDPtr(6000000), StartYear: rshIntPtr(2031)},
					},
					Medicare: &planning.RetirementStrategyMedicareConfig{
						Enrollees: []planning.RetirementStrategyMedicareEnrollee{
							{PersonID: "spouse_a", StartYear: 2026},
							{PersonID: "spouse_b", StartYear: 2026},
						},
					},
				},
				Strategies: strategies,
			})
			if err != nil {
				t.Fatalf("inline CompareRetirementStrategy: %v", err)
			}
			savedJSON, err := json.Marshal(savedRes)
			if err != nil {
				t.Fatalf("marshal savedRes: %v", err)
			}
			inlineJSON, err := json.Marshal(inlineRes)
			if err != nil {
				t.Fatalf("marshal inlineRes: %v", err)
			}
			if !bytes.Equal(savedJSON, inlineJSON) {
				t.Fatalf("saved scenario result diverged from inline result")
			}

			// Verify read-only behavior: scenario revision unchanged.
			afterCase3, err := h.GetScenario(ctx, "retire-case3")
			if err != nil {
				t.Fatalf("GetScenario(retire-case3): %v", err)
			}
			if afterCase3.Revision != case3Info.Revision {
				t.Fatalf("retire-case3 revision mutated: got %d, want %d", afterCase3.Revision, case3Info.Revision)
			}

			// 2. AC6: Live linked Budget cash updates reflected on re-read with zero mutations.
			budgetInfo, err := h.CreateScenario(ctx, "linked-cash", singleBudgetCashPlan())
			if err != nil {
				t.Fatalf("CreateScenario(linked-cash): %v", err)
			}
			baseSingleStrat := []planning.RetirementStrategyConfig{
				{ID: "taxable_first", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst},
			}
			beforeLink, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:     "linked-cash",
				TaxableBasis: rshUSDPtr(12000000),
				Strategies:   baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("beforeLink CompareRetirementStrategy: %v", err)
			}
			if beforeLink.Status != "complete" {
				t.Fatalf("beforeLink status = %q, want complete (%+v)", beforeLink.Status, beforeLink.Issues)
			}
			yBefore := beforeLink.Strategies[0].Years[0]
			if yBefore.CashWithdrawal.Cents() != 1000000 || yBefore.TaxableWithdrawal.Cents() != 5000000 || yBefore.EndingCash.Cents() != 0 {
				t.Fatalf("beforeLink cash=%s taxable=%s endingCash=%s, want 10000.00/50000.00/0.00",
					yBefore.CashWithdrawal, yBefore.TaxableWithdrawal, yBefore.EndingCash)
			}

			// Link opening Budget cash ($24,321.45 non-round dollar amount).
			cashRev, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(2432145), "")
			if err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			linkedInfo, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
				Scenario: "linked-cash",
				Revision: budgetInfo.Revision,
				Action:   planning.LinkBudgetCash,
				Month:    "opening",
			})
			if err != nil {
				t.Fatalf("UseBudgetCash(link): %v", err)
			}

			afterLink1, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:     "linked-cash",
				TaxableBasis: rshUSDPtr(12000000),
				Strategies:   baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("afterLink1 CompareRetirementStrategy: %v", err)
			}
			yLink1 := afterLink1.Strategies[0].Years[0]
			if yLink1.CashWithdrawal.Cents() != 2432145 || yLink1.TaxableWithdrawal.Cents() != 3567855 || yLink1.EndingCash.Cents() != 0 {
				t.Fatalf("afterLink1 cash=%s taxable=%s endingCash=%s, want 24321.45/35678.55/0.00",
					yLink1.CashWithdrawal, yLink1.TaxableWithdrawal, yLink1.EndingCash)
			}

			// Update Budget cash to $75,123.45 and re-read without editing the scenario.
			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(7512345), cashRev); err != nil {
				t.Fatalf("SetOpeningCash update: %v", err)
			}
			afterLink2, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:     "linked-cash",
				TaxableBasis: rshUSDPtr(12000000),
				Strategies:   baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("afterLink2 CompareRetirementStrategy: %v", err)
			}
			yLink2 := afterLink2.Strategies[0].Years[0]
			if yLink2.CashWithdrawal.Cents() != 6000000 || yLink2.TaxableWithdrawal.Cents() != 0 || yLink2.EndingCash.Cents() != 1512345 {
				t.Fatalf("afterLink2 cash=%s taxable=%s endingCash=%s, want 60000.00/0.00/15123.45",
					yLink2.CashWithdrawal, yLink2.TaxableWithdrawal, yLink2.EndingCash)
			}

			// Confirm zero mutations / preserved scenario revision.
			recAfterLink, err := h.GetScenario(ctx, "linked-cash")
			if err != nil {
				t.Fatalf("GetScenario(linked-cash): %v", err)
			}
			if recAfterLink.Revision != linkedInfo.Revision {
				t.Fatalf("linked-cash revision mutated: got %d, want %d", recAfterLink.Revision, linkedInfo.Revision)
			}

			// 3. Missing and archived scenarios return ErrScenarioNotFound.
			if _, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:   "missing-scenario",
				Strategies: baseSingleStrat,
			}); !errors.Is(err, planning.ErrScenarioNotFound) {
				t.Fatalf("missing scenario err = %v, want ErrScenarioNotFound", err)
			}

			if _, err := h.ArchiveScenario(ctx, "linked-cash", linkedInfo.Revision); err != nil {
				t.Fatalf("ArchiveScenario: %v", err)
			}
			if _, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:   "linked-cash",
				Strategies: baseSingleStrat,
			}); !errors.Is(err, planning.ErrScenarioNotFound) {
				t.Fatalf("archived scenario err = %v, want ErrScenarioNotFound", err)
			}

			// 4. insufficient_input for missing taxableBasis when stocks > $0.00.
			noBasisRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:   "retire-case3",
				Strategies: baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("missing taxableBasis returned err: %v", err)
			}
			if noBasisRes.Status != "insufficient_input" {
				t.Fatalf("noBasisRes.Status = %q, want insufficient_input", noBasisRes.Status)
			}
			if noBasisRes.Strategies == nil || len(noBasisRes.Strategies) != 0 {
				t.Fatalf("noBasisRes.Strategies = %#v, want empty non-nil slice", noBasisRes.Strategies)
			}
			assertRSHHasIssue(t, noBasisRes.Issues, "missing_taxable_basis", "/taxableBasis")

			// Verify JSON encodes strategies as [] (not null).
			noBasisRaw, err := json.Marshal(noBasisRes)
			if err != nil {
				t.Fatalf("marshal noBasisRes: %v", err)
			}
			if !bytes.Contains(noBasisRaw, []byte(`"strategies":[]`)) {
				t.Fatalf("expected non-null empty strategies array in JSON: %s", noBasisRaw)
			}

			// 5. insufficient_input for missing priorMagi (both via saved medicareSurcharges missing 2025
			// lookback and via top-level medicare override without priorMagi, plus combined taxableBasis + priorMagi).
			noPrior2025Plan := case3SavedPlan()
			noPrior2025Plan.HouseholdRMD.MedicareSurcharges.People = []planning.MedicareBeneficiary{
				{
					PersonID: "spouse_a",
					PartB:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2026-12"},
					PartD:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2026-12"},
				},
			}
			noPrior2025Plan.HouseholdRMD.MedicareSurcharges.HistoricalIncome = []planning.MedicareHistoricalIncome{
				{IncomeYear: 2024, MAGI: planning.USDFromCents(10000000), FilingStatus: planning.FilingStatusMarriedJoint},
			}
			if _, err := h.CreateScenario(ctx, "no-prior-magi", noPrior2025Plan); err != nil {
				t.Fatalf("CreateScenario(no-prior-magi): %v", err)
			}
			noPriorOnly, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:     "no-prior-magi",
				TaxableBasis: rshUSDPtr(21000000),
				Strategies:   baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("missing priorMagi returned err: %v", err)
			}
			if noPriorOnly.Status != "insufficient_input" || len(noPriorOnly.Strategies) != 0 {
				t.Fatalf("noPriorOnly = status %q strategies %d", noPriorOnly.Status, len(noPriorOnly.Strategies))
			}
			assertRSHHasIssue(t, noPriorOnly.Issues, "missing_prior_magi", "/priorMagi")

			bothMissing, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:   "no-prior-magi",
				Strategies: baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("bothMissing returned err: %v", err)
			}
			if bothMissing.Status != "insufficient_input" || len(bothMissing.Strategies) != 0 {
				t.Fatalf("bothMissing = status %q strategies %d", bothMissing.Status, len(bothMissing.Strategies))
			}
			assertRSHHasIssue(t, bothMissing.Issues, "missing_taxable_basis", "/taxableBasis")
			assertRSHHasIssue(t, bothMissing.Issues, "missing_prior_magi", "/priorMagi")

			// Scenario without medicareSurcharges + top-level medicare override without priorMagi -> /priorMagi.
			noMedPlan := case3SavedPlan()
			noMedPlan.HouseholdRMD.MedicareSurcharges = nil
			if _, err := h.CreateScenario(ctx, "no-medicare", noMedPlan); err != nil {
				t.Fatalf("CreateScenario(no-medicare): %v", err)
			}
			medOverrideNoPrior, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:     "no-medicare",
				TaxableBasis: rshUSDPtr(21000000),
				Medicare: &planning.RetirementStrategyMedicareConfig{
					Enrollees: []planning.RetirementStrategyMedicareEnrollee{{PersonID: "spouse_a", StartYear: 2026}},
				},
				Strategies: baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("medOverrideNoPrior err: %v", err)
			}
			if medOverrideNoPrior.Status != "insufficient_input" || len(medOverrideNoPrior.Strategies) != 0 {
				t.Fatalf("medOverrideNoPrior status=%q strategies=%d", medOverrideNoPrior.Status, len(medOverrideNoPrior.Strategies))
			}
			assertRSHHasIssue(t, medOverrideNoPrior.Issues, "missing_prior_magi", "/priorMagi")

			// 6. Zero stocks does not require taxableBasis.
			zeroStocksPlan := singleBudgetCashPlan()
			zeroStocksPlan.Stocks.InitialValue = planning.USDFromCents(0)
			if _, err := h.CreateScenario(ctx, "zero-stocks", zeroStocksPlan); err != nil {
				t.Fatalf("CreateScenario(zero-stocks): %v", err)
			}
			zeroStocksRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:   "zero-stocks",
				Strategies: baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("zero-stocks CompareRetirementStrategy: %v", err)
			}
			if zeroStocksRes.Status != "complete" {
				t.Fatalf("zero-stocks status = %q, want complete (%+v)", zeroStocksRes.Status, zeroStocksRes.Issues)
			}

			// 7. Missing plan prerequisites (householdRmd, seniorDeductions.taxpayerBirthDates, desiredAnnualSpend).
			noRmdPlan := zeroStocksPlan
			noRmdPlan.HouseholdRMD = nil
			if _, err := h.CreateScenario(ctx, "no-rmd", noRmdPlan); err != nil {
				t.Fatalf("CreateScenario(no-rmd): %v", err)
			}
			noRmdRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:   "no-rmd",
				Strategies: baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("no-rmd returned err: %v", err)
			}
			if noRmdRes.Status != "insufficient_input" || noRmdRes.Strategies == nil || len(noRmdRes.Strategies) != 0 {
				t.Fatalf("no-rmd status=%q strategies=%#v", noRmdRes.Status, noRmdRes.Strategies)
			}
			if noRmdRes.StatutoryTaxYears == nil || noRmdRes.ProjectedTaxYears == nil {
				t.Fatalf("expected non-nil tax year slices on insufficient_input result")
			}
			assertRSHHasIssue(t, noRmdRes.Issues, "missing_household_rmd", "/scenario")

			noBirthDatesPlan := zeroStocksPlan
			noBirthDatesPlan.HouseholdRMD = &planning.HouseholdRMD{
				FirstCalendarYear:   2026,
				FilingStatus:        planning.FilingStatusSingle,
				OtherOrdinaryIncome: planning.USDFromCents(0),
				Accounts:            zeroStocksPlan.HouseholdRMD.Accounts,
			}
			if _, err := h.CreateScenario(ctx, "no-birthdates", noBirthDatesPlan); err != nil {
				t.Fatalf("CreateScenario(no-birthdates): %v", err)
			}
			noBirthDatesRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:   "no-birthdates",
				Strategies: baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("no-birthdates returned err: %v", err)
			}
			if noBirthDatesRes.Status != "insufficient_input" || len(noBirthDatesRes.Strategies) != 0 {
				t.Fatalf("no-birthdates status=%q strategies=%d", noBirthDatesRes.Status, len(noBirthDatesRes.Strategies))
			}
			assertRSHHasIssue(t, noBirthDatesRes.Issues, "missing_taxpayer_birth_dates", "/scenario")

			noSpendPlan := zeroStocksPlan
			noSpendPlan.DesiredAnnualSpend = nil
			if _, err := h.CreateScenario(ctx, "no-spend", noSpendPlan); err != nil {
				t.Fatalf("CreateScenario(no-spend): %v", err)
			}
			noSpendRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
				Scenario:   "no-spend",
				Strategies: baseSingleStrat,
			})
			if err != nil {
				t.Fatalf("no-spend returned err: %v", err)
			}
			if noSpendRes.Status != "insufficient_input" || len(noSpendRes.Strategies) != 0 {
				t.Fatalf("no-spend status=%q strategies=%d", noSpendRes.Status, len(noSpendRes.Strategies))
			}
			assertRSHHasIssue(t, noSpendRes.Issues, "missing_desired_annual_spend", "/scenario")
		})
	}
}

func TestHouseholdCompareRetirementStrategyOverridesAndEdgeCases(t *testing.T) {
	ctx := context.Background()
	h := openRetirementHouseholdBackend(t, "memory")

	// 1. Saved scenario with marketplaceCoverage (Case 5 ACA 400% FPL guardrail) + top-level ACA override.
	acaPlan := planning.Plan{
		Age:                rshFloatPtr(60),
		RetirementAge:      rshFloatPtr(60),
		LifeExpectancy:     rshFloatPtr(90),
		Years:              3,
		DesiredAnnualSpend: rshUSDPtr(4000000),
		InflationRate:      rshFloatPtr(0.03),
		Cash: &planning.Cash{
			InitialValue:           planning.USDFromCents(5000000),
			AnnualAppreciationRate: 0,
		},
		Stocks: planning.Stocks{
			InitialValue:           planning.USDFromCents(0),
			AnnualAppreciationRate: 0,
		},
		HouseholdRMD: &planning.HouseholdRMD{
			FirstCalendarYear:   2026,
			FilingStatus:        planning.FilingStatusSingle,
			OtherOrdinaryIncome: planning.USDFromCents(4000000),
			SeniorDeductions: &planning.SeniorDeductions{
				TaxpayerBirthDates: []string{"1966-04-01"},
			},
			Accounts: []planning.HouseholdIRA{
				{
					ID:                   rshStrPtr("ira"),
					BirthYear:            1966,
					PriorDecemberBalance: planning.USDFromCents(20000000),
					AnnualReturn:         0,
				},
			},
			IncomeTaxFunding: &planning.IncomeTaxFunding{
				IncomeBasis:              planning.IncomeBasisGross,
				AnnualFederalWithholding: planning.USDFromCents(0),
			},
			MarketplaceCoverage: &planning.MarketplaceCoverage{
				StartMonth:               "2026-01",
				EndMonth:                 "2026-12",
				HouseholdSize:            1,
				State:                    "CA",
				MonthlyBenchmarkPremium:  planning.USDFromCents(80000), // $9,600/yr
				MonthlyEnrollmentPremium: planning.USDFromCents(80000), // $9,600/yr
				AdditionalAnnualMAGI:     planning.USDFromCents(0),
				Eligibility:              planning.HouseholdRMDMarketplaceCoverageEligibilityKindEligibleFederalCoverage,
				PremiumTreatment:         planning.HouseholdRMDMarketplaceCoveragePremiumTreatmentKindChargeGross,
			},
		},
	}
	if _, err := h.CreateScenario(ctx, "aca-bridge", acaPlan); err != nil {
		t.Fatalf("CreateScenario(aca-bridge): %v", err)
	}

	acaStrategies := []planning.RetirementStrategyConfig{
		{
			ID:              "guarded",
			WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst,
			RothConversion: &planning.RetirementStrategyRothConfig{
				TargetBracketRateBps: rshIntPtr(2200),
				AvoidACACliff:        true,
				ConversionTaxSource:  planning.RetirementConversionTaxOutside,
			},
		},
	}

	// Override years=1 and inflationBps=0 -> exact Case 5 (2026 CA 400% FPL = $62,600.00).
	acaRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
		Scenario:     "aca-bridge",
		Years:        rshIntPtr(1),
		InflationBps: rshIntPtr(0),
		Strategies:   acaStrategies,
	})
	if err != nil {
		t.Fatalf("aca-bridge CompareRetirementStrategy: %v", err)
	}
	if acaRes.Status != "complete" || acaRes.Years != 1 {
		t.Fatalf("acaRes status=%q years=%d issues=%+v", acaRes.Status, acaRes.Years, acaRes.Issues)
	}
	yACA := acaRes.Strategies[0].Years[0]
	if yACA.MAGI.Cents() != 6260000 || yACA.ACACredit.Cents() != 336504 || yACA.ACANetPremium.Cents() != 623496 || yACA.ACACliffCrossed {
		t.Fatalf("ACA guarded 2026: magi=%s credit=%s net=%s cliff=%v, want 62600.00/3365.04/6234.96/false",
			yACA.MAGI, yACA.ACACredit, yACA.ACANetPremium, yACA.ACACliffCrossed)
	}
	if yACA.RothConversionCapReason != planning.RetirementRothCapACA {
		t.Fatalf("rothConversionCapReason = %q, want %q", yACA.RothConversionCapReason, planning.RetirementRothCapACA)
	}

	// Top-level ACA override (Alaska higher FPL -> 400% FPL = $78,200.00) + healthcareInflationBps + firstCalendarYear override.
	acaOverrideRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
		Scenario:               "aca-bridge",
		FirstCalendarYear:      rshIntPtr(2027),
		Years:                  rshIntPtr(2),
		InflationBps:           rshIntPtr(200),
		HealthcareInflationBps: rshIntPtr(500),
		ACA: &planning.RetirementStrategyACAConfig{
			StartYear:               2027,
			EndYear:                 2028,
			State:                   "AK",
			HouseholdSize:           1,
			AnnualBenchmarkPremium:  planning.USDFromCents(1200000),
			AnnualEnrollmentPremium: planning.USDFromCents(1200000),
		},
		Strategies: acaStrategies,
	})
	if err != nil {
		t.Fatalf("aca-override CompareRetirementStrategy: %v", err)
	}
	if acaOverrideRes.Status != "complete" || acaOverrideRes.FirstCalendarYear != 2027 || acaOverrideRes.Years != 2 {
		t.Fatalf("acaOverrideRes status=%q firstYear=%d years=%d", acaOverrideRes.Status, acaOverrideRes.FirstCalendarYear, acaOverrideRes.Years)
	}
	if len(acaOverrideRes.StatutoryTaxYears) != 0 || !slices.Equal(acaOverrideRes.ProjectedTaxYears, []int{2027, 2028}) {
		t.Fatalf("tax year tags: statutory=%v projected=%v", acaOverrideRes.StatutoryTaxYears, acaOverrideRes.ProjectedTaxYears)
	}
	if acaOverrideRes.Strategies[0].Years[0].ACAGrossPremium.Cents() != 1200000 {
		t.Fatalf("2027 ACA gross premium = %s, want 12000.00", acaOverrideRes.Strategies[0].Years[0].ACAGrossPremium)
	}
	if acaOverrideRes.Strategies[0].Years[1].ACAGrossPremium.Cents() != 1260000 {
		t.Fatalf("2028 ACA gross premium = %s, want 12600.00 (500 bps healthcareInflationBps override)", acaOverrideRes.Strategies[0].Years[1].ACAGrossPremium)
	}

	// 2. Top-level priorMagi + medicare + irmaaIndexing overrides on saved scenario.
	if _, err := h.CreateScenario(ctx, "med-case3", case3SavedPlan()); err != nil {
		t.Fatalf("CreateScenario(med-case3): %v", err)
	}
	// Override 2024 priorMagi to $250,000 (triggers 2026 MFJ Tier 1 IRMAA) while keeping 2025 from scenario historicalIncome.
	priorOverrideRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
		Scenario:      "med-case3",
		Years:         rshIntPtr(2),
		TaxableBasis:  rshUSDPtr(21000000),
		IRMAAIndexing: specialist.IRMAAIndexingFrozen,
		PriorMAGI: []planning.RetirementStrategyPriorMAGI{
			{IncomeYear: 2024, MAGI: planning.USDFromCents(25000000)},
		},
		Strategies: []planning.RetirementStrategyConfig{
			{ID: "base", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst},
		},
	})
	if err != nil {
		t.Fatalf("priorOverrideRes error: %v", err)
	}
	if priorOverrideRes.Status != "complete" {
		t.Fatalf("priorOverrideRes status=%q issues=%+v", priorOverrideRes.Status, priorOverrideRes.Issues)
	}
	if priorOverrideRes.Strategies[0].Years[0].IRMAATier != 1 || priorOverrideRes.Strategies[0].Years[0].IRMAASurcharge.Cents() <= 0 {
		t.Fatalf("expected 2026 Tier 1 IRMAA surcharge from overridden 2024 priorMagi, got tier=%d surcharge=%s",
			priorOverrideRes.Strategies[0].Years[0].IRMAATier, priorOverrideRes.Strategies[0].Years[0].IRMAASurcharge)
	}
	if priorOverrideRes.Strategies[0].Years[1].IRMAATier != 0 || priorOverrideRes.Strategies[0].Years[1].IRMAASurcharge.Cents() != 0 {
		t.Fatalf("expected 2027 Tier 0 IRMAA surcharge from scenario 2025 historicalIncome, got tier=%d surcharge=%s",
			priorOverrideRes.Strategies[0].Years[1].IRMAATier, priorOverrideRes.Strategies[0].Years[1].IRMAASurcharge)
	}

	// Override medicare with empty enrollees disables Medicare IRMAA even when 2025 priorMagi is omitted.
	noPriorPlan := case3SavedPlan()
	noPriorPlan.HouseholdRMD.MedicareSurcharges.People = []planning.MedicareBeneficiary{
		{
			PersonID: "spouse_a",
			PartB:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2026-12"},
		},
	}
	noPriorPlan.HouseholdRMD.MedicareSurcharges.HistoricalIncome = []planning.MedicareHistoricalIncome{
		{IncomeYear: 2024, MAGI: planning.USDFromCents(10000000), FilingStatus: planning.FilingStatusMarriedJoint},
	}
	if _, err := h.CreateScenario(ctx, "med-override-off", noPriorPlan); err != nil {
		t.Fatalf("CreateScenario(med-override-off): %v", err)
	}
	medOffRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
		Scenario:     "med-override-off",
		Years:        rshIntPtr(2),
		TaxableBasis: rshUSDPtr(21000000),
		Medicare:     &planning.RetirementStrategyMedicareConfig{Enrollees: []planning.RetirementStrategyMedicareEnrollee{}},
		Strategies: []planning.RetirementStrategyConfig{
			{ID: "base", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst},
		},
	})
	if err != nil {
		t.Fatalf("medOffRes error: %v", err)
	}
	if medOffRes.Status != "complete" || medOffRes.Strategies[0].Summary.TotalIRMAASurcharge.Cents() != 0 {
		t.Fatalf("medOffRes status=%q irmaa=%s", medOffRes.Status, medOffRes.Strategies[0].Summary.TotalIRMAASurcharge)
	}

	// 3. Invalid requests and unsupported elections on saved scenario.
	baseStrat := []planning.RetirementStrategyConfig{
		{ID: "base", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst},
	}

	// Blank / NUL scenario ID -> invalid_input at /scenario.
	for _, badID := range []string{"   ", "bad\x00id"} {
		_, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
			Scenario:   badID,
			Strategies: baseStrat,
		})
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("bad scenario %q err = %v, want ErrInvalidInput", badID, err)
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != "/scenario" {
			t.Fatalf("bad scenario %q pointer = %q (ok=%v), want /scenario", badID, ptr, ok)
		}
	}

	// Both scenario and household -> invalid_input at /scenario.
	_, err = h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
		Scenario: "med-case3",
		Household: &planning.RetirementStrategyHousehold{
			FilingStatus:       "single",
			TaxpayerBirthDates: []string{"1961-01-15"},
			BaseAnnualSpending: planning.USDFromCents(5000000),
		},
		Strategies: baseStrat,
	})
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("both scenario and household err = %v, want ErrInvalidInput", err)
	}
	if ptr, ok := planning.InputPointer(err); !ok || ptr != "/scenario" {
		t.Fatalf("both scenario and household pointer = %q, want /scenario", ptr)
	}

	// taxableBasis > stocks -> invalid_input at /taxableBasis.
	_, err = h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
		Scenario:     "med-case3",
		TaxableBasis: rshUSDPtr(35000000),
		Strategies:   baseStrat,
	})
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("taxableBasis > stocks err = %v, want ErrInvalidInput", err)
	}
	if ptr, ok := planning.InputPointer(err); !ok || ptr != "/taxableBasis" {
		t.Fatalf("taxableBasis > stocks pointer = %q, want /taxableBasis", ptr)
	}

	// Standalone CompareRetirementStrategy rejects scenario at /scenario.
	_, err = planning.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
		Scenario:   "med-case3",
		Strategies: baseStrat,
	})
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("standalone scenario err = %v, want ErrInvalidInput", err)
	}
	if ptr, ok := planning.InputPointer(err); !ok || ptr != "/scenario" {
		t.Fatalf("standalone scenario pointer = %q, want /scenario", ptr)
	}

	// requiredTaxTreatments: ["state_tax"] returns status: unsupported even when taxableBasis is omitted.
	unsupRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
		Scenario:              "med-case3",
		RequiredTaxTreatments: []string{"state_tax"},
		Strategies:            baseStrat,
	})
	if err != nil {
		t.Fatalf("unsupported treatment err: %v", err)
	}
	if unsupRes.Status != "unsupported" || len(unsupRes.Strategies) != 0 {
		t.Fatalf("unsupRes status=%q strategies=%d", unsupRes.Status, len(unsupRes.Strategies))
	}
	assertRSHHasIssue(t, unsupRes.Issues, "state_tax", "/requiredTaxTreatments/0")

	// Inline delegation through (*Household).CompareRetirementStrategy when Scenario == "".
	inlineDelegated, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
		FirstCalendarYear: rshIntPtr(2026),
		Years:             rshIntPtr(1),
		Household: &planning.RetirementStrategyHousehold{
			FilingStatus:       "single",
			TaxpayerBirthDates: []string{"1958-06-15"},
			BaseAnnualSpending: planning.USDFromCents(6000000),
			Taxable:            rshUSDPtr(20000000),
			TaxableBasis:       rshUSDPtr(12000000),
		},
		Strategies: baseStrat,
	})
	if err != nil {
		t.Fatalf("inline delegation err: %v", err)
	}
	if inlineDelegated.Status != "complete" || inlineDelegated.Strategies[0].Years[0].FederalTotalTax.Cents() != 0 {
		t.Fatalf("inline delegation unexpected result: %+v", inlineDelegated)
	}

	// 4. Social Security derivation without birthYear (single filer via plan.Age) + weighted Roth return + sole_spouse Table II RMD.
	weightedPlan := singleBudgetCashPlan()
	weightedPlan.Stocks.InitialValue = planning.USDFromCents(0)
	weightedPlan.HouseholdRMD.FilingStatus = planning.FilingStatusMarriedJoint
	weightedPlan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates = []string{"1951-01-15", "1968-01-15"}
	weightedPlan.HouseholdRMD.Accounts = []planning.HouseholdIRA{
		{
			// Omit ID to exercise deterministic fallback ID generation ("ira-1").
			OwnerID:              rshStrPtr("A"),
			BirthYear:            1951, // age 75 in 2026 -> RMD active
			PriorDecemberBalance: planning.USDFromCents(10000000),
			AnnualReturn:         0,
			Beneficiary: &planning.RMDBeneficiary{
				Designation:     planning.RMDBeneficiaryDesignationSoleSpouse,
				SpouseID:        rshStrPtr("B"),
				SpouseBirthDate: rshStrPtr("1968-01-15"), // 17 years younger -> IRS Table II divisor 29.9
			},
		},
	}
	weightedPlan.HouseholdRMD.RothAccounts = []planning.HouseholdRothIRA{
		{ID: "r1", OwnerID: "A", OpeningBalance: planning.USDFromCents(6000000), AnnualReturn: 0.06},
		{ID: "r2", OwnerID: "B", OpeningBalance: planning.USDFromCents(4000000), AnnualReturn: 0.04},
	}
	weightedPlan.SocialSecurity = []planning.SocialSecurity{
		{
			Name:          rshStrPtr("Primary"),
			MonthlyAmount: planning.USDFromCents(200000), // $24,000/yr
			StartAge:      68,                            // matches plan.Age=68 -> starts 2026
		},
	}
	if _, err := h.CreateScenario(ctx, "weighted-table2", weightedPlan); err != nil {
		t.Fatalf("CreateScenario(weighted-table2): %v", err)
	}
	wRes, err := h.CompareRetirementStrategy(ctx, planning.RetirementStrategyRequest{
		Scenario:   "weighted-table2",
		Strategies: baseStrat,
	})
	if err != nil {
		t.Fatalf("weighted-table2 err: %v", err)
	}
	if wRes.Status != "complete" {
		t.Fatalf("weighted-table2 status=%q issues=%+v", wRes.Status, wRes.Issues)
	}
	yW := wRes.Strategies[0].Years[0]
	// IRS Pub. 590-B Table II (age 75, spouse age 58): divisor = 29.9 -> RMD = round($100,000 * 10 / 299) = $3,344.48
	// (distinct from Table III divisor 24.6 -> $4,065.04).
	if yW.RMDTotal.Cents() != 334448 {
		t.Errorf("Table II RMD = %s, want 3344.48", yW.RMDTotal)
	}
	if yW.SocialSecurityGross.Cents() != 2400000 {
		t.Errorf("SS gross = %s, want 24000.00", yW.SocialSecurityGross)
	}
	// Balance-weighted Roth return = (60k*6% + 40k*4%)/100k = 5.20% -> $100,000 * 1.052 = $105,200.00.
	if yW.EndingRoth.Cents() != 10520000 {
		t.Errorf("endingRoth = %s, want 105200.00 (5.20%% weighted return)", yW.EndingRoth)
	}
}
