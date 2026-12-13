package main

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestHouseholdCompareCharitableGivingStoreBackends(t *testing.T) {
	var (
		completeBaseline   *planning.CharitableGivingComparisonResult
		incompleteBaseline *planning.CharitableGivingComparisonResult
	)

	mustPrice := func(t *testing.T, raw string) planning.UnitPrice {
		t.Helper()
		p, err := planning.ParseUnitPrice(raw)
		if err != nil {
			t.Fatalf("ParseUnitPrice(%q): %v", raw, err)
		}
		return p
	}
	mustQuoteTime := func(t *testing.T, date string) time.Time {
		t.Helper()
		ts, err := time.Parse(time.RFC3339, date+"T20:00:00Z")
		if err != nil {
			t.Fatalf("parse quote time %q: %v", date, err)
		}
		return ts
	}

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var (
				h   *planning.Household
				err error
			)
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "charitable-store.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// Seed active taxable brokerage account with:
			// - Case F3 boundary short-term lot (2025-06-15 at asOf 2026-06-15 -> excluded)
			// - Case F3 eligible LTCG lot (2025-06-14 -> 50% gain ratio)
			// - Higher-gain LTCG lot (2020-01-10 -> 80% gain ratio, selected first + partially sliced)
			// - Loss lot (2021-02-01 -> excluded)
			basisShort := planning.USDFromCents(10000_00)
			basisLong := planning.USDFromCents(10000_00)
			basisHigh := planning.USDFromCents(10000_00)
			basisLoss := planning.USDFromCents(12000_00)
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "taxable-main",
					Name:        "Main Taxable Brokerage",
					Owners:      []string{"Alex"},
					Institution: "Example Brokerage",
					Kind:        "brokerage",
					AsOf:        "2026-06-15",
					Balance:     planning.KnownBalance(planning.USDFromCents(100000_00)),
					Holdings: []planning.InvestmentHolding{
						{
							Name:       "VTI Short",
							Symbol:     "VTI",
							AssetClass: "us_equity",
							Value:      planning.USDFromCents(20000_00),
							CostBasis:  &basisShort,
							Lot:        &planning.BrokerageLot{ID: "lot-short-f3", Acquired: "2025-06-15", Shares: 100},
						},
						{
							Name:       "VTI Long",
							Symbol:     "VTI",
							AssetClass: "us_equity",
							Value:      planning.USDFromCents(20000_00),
							CostBasis:  &basisLong,
							Lot:        &planning.BrokerageLot{ID: "lot-long-f3", Acquired: "2025-06-14", Shares: 100},
						},
						{
							Name:       "QQQ High Gain",
							Symbol:     "QQQ",
							AssetClass: "us_equity",
							Value:      planning.USDFromCents(50000_00),
							CostBasis:  &basisHigh,
							Lot:        &planning.BrokerageLot{ID: "lot-high-gain", Acquired: "2020-01-10", Shares: 100},
						},
						{
							Name:       "BND Loss",
							Symbol:     "BND",
							AssetClass: "us_equity",
							Value:      planning.USDFromCents(10000_00),
							CostBasis:  &basisLoss,
							Lot:        &planning.BrokerageLot{ID: "lot-loss", Acquired: "2021-02-01", Shares: 100},
						},
					},
				},
			}); err != nil {
				t.Fatal(err)
			}

			// Seed an archived brokerage account that must be excluded with archived_account.
			basisArch := planning.USDFromCents(1000_00)
			arch, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "taxable-archived",
					Name:        "Archived Brokerage",
					Owners:      []string{"Alex"},
					Institution: "Example Brokerage",
					Kind:        "brokerage",
					AsOf:        "2026-06-01",
					Balance:     planning.KnownBalance(planning.USDFromCents(10000_00)),
					Holdings: []planning.InvestmentHolding{
						{
							Name:       "QQQ",
							Symbol:     "QQQ",
							AssetClass: "us_equity",
							Value:      planning.USDFromCents(10000_00),
							CostBasis:  &basisArch,
							Lot:        &planning.BrokerageLot{ID: "lot-arch", Acquired: "2019-01-01", Shares: 20},
						},
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveInvestmentAccount(ctx, "taxable-archived", arch.Revision); err != nil {
				t.Fatal(err)
			}

			// Seed Traditional IRA with prior Dec 31 valuation.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "ira-retire",
					Name:        "Traditional IRA",
					Owners:      []string{"Alex"},
					Institution: "Example Custodian",
					Kind:        "traditional-ira",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(planning.USDFromCents(500000_00)),
				},
			}); err != nil {
				t.Fatal(err)
			}

			// Seed scenario providing filing status & taxpayer birth dates.
			plan := testPlan()
			iraID := "ira-retire"
			ownerID := "Alex"
			plan.HouseholdRMD = &planning.HouseholdRMD{
				FirstCalendarYear:   2026,
				FilingStatus:        planning.FilingStatusMarriedJoint,
				OtherOrdinaryIncome: planning.USDFromCents(180000_00),
				SeniorDeductions: &planning.SeniorDeductions{
					TaxpayerBirthDates: []string{"1953-06-15", "1953-06-15"},
				},
				Accounts: []planning.HouseholdIRA{
					{
						ID:                   &iraID,
						OwnerID:              &ownerID,
						BirthYear:            1953,
						PriorDecemberBalance: planning.USDFromCents(400000_00),
						AnnualReturn:         0,
					},
				},
			}
			if _, err := h.CreateScenario(ctx, "retire-charitable", plan); err != nil {
				t.Fatal(err)
			}

			// Save exact same-day quotes on 2026-06-15.
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
				{Symbol: "VTI", Price: mustPrice(t, "200.00"), AsOf: mustQuoteTime(t, "2026-06-15"), Source: "test"},
				{Symbol: "QQQ", Price: mustPrice(t, "500.00"), AsOf: mustQuoteTime(t, "2026-06-15"), Source: "test"},
				{Symbol: "BND", Price: mustPrice(t, "100.00"), AsOf: mustQuoteTime(t, "2026-06-15"), Source: "test"},
			}); err != nil {
				t.Fatal(err)
			}

			beforeState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			includeLots := true
			includeRMD := true
			zero := 0
			req := planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:             2026,
				Years:                         3,
				BunchYears:                    3,
				AnnualGiving:                  planning.USDFromCents(10000_07),
				OrdinaryIncome:                planning.USDFromCents(200000_00),
				OtherItemizedDeductions:       planning.USDFromCents(18000_00),
				MedicareEnrollees:             &zero,
				IncludeRMDInOrdinaryIncome:    &includeRMD,
				AsOf:                          "2026-06-15",
				IncludeHouseholdBrokerageLots: &includeLots,
				IRAAccountIDs:                 []string{"ira-retire"},
				ScenarioID:                    "retire-charitable",
			}

			res, err := h.CompareCharitableGiving(ctx, req)
			if err != nil {
				t.Fatalf("backend %s CompareCharitableGiving(complete): %v", backend, err)
			}

			// Verify zero DB mutations.
			afterState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(beforeState, afterState) {
				t.Fatalf("backend %s mutated household state during read-only CompareCharitableGiving", backend)
			}

			if res.HouseholdValuation == nil || res.HouseholdValuation.ValuationStatus != "complete" {
				t.Fatalf("backend %s HouseholdValuation = %+v, want complete", backend, res.HouseholdValuation)
			}
			fmv, known := res.HouseholdValuation.EligibleAppreciatedFMV.Value()
			if !known || fmv != planning.USDFromCents(70000_00) {
				t.Fatalf("backend %s EligibleAppreciatedFMV = (%s, known=%v), want (70000.00, true)", backend, fmv, known)
			}
			if res.HouseholdValuation.HydratedIRACount != 1 {
				t.Fatalf("backend %s HydratedIRACount = %d, want 1", backend, res.HouseholdValuation.HydratedIRACount)
			}
			if res.FilingStatus != "married_joint" {
				t.Fatalf("backend %s FilingStatus = %q, want married_joint", backend, res.FilingStatus)
			}

			// Also verify stale-quote incomplete diagnostics on asOf 2026-06-16 (quotes are dated 2026-06-15).
			reqStale := req
			reqStale.AsOf = "2026-06-16"
			resStale, err := h.CompareCharitableGiving(ctx, reqStale)
			if err != nil {
				t.Fatalf("backend %s CompareCharitableGiving(stale): %v", backend, err)
			}
			if resStale.HouseholdValuation == nil || resStale.HouseholdValuation.ValuationStatus != "incomplete" {
				t.Fatalf("backend %s stale HouseholdValuation = %+v, want incomplete", backend, resStale.HouseholdValuation)
			}
			if _, staleKnown := resStale.HouseholdValuation.EligibleAppreciatedFMV.Value(); staleKnown {
				t.Fatalf("backend %s stale EligibleAppreciatedFMV.Known = true, want false", backend)
			}

			if completeBaseline == nil {
				copiedComplete := res
				completeBaseline = &copiedComplete
				copiedIncomplete := resStale
				incompleteBaseline = &copiedIncomplete
			} else {
				if !reflect.DeepEqual(*completeBaseline, res) {
					t.Fatalf("backend %s complete result diverged from memory baseline", backend)
				}
				if !reflect.DeepEqual(*incompleteBaseline, resStale) {
					t.Fatalf("backend %s incomplete result diverged from memory baseline", backend)
				}
			}
		})
	}
}
