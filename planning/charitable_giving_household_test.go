package planning_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

type spyReadOnlyStore struct {
	inner       household.Store
	viewCalls   atomic.Int64
	updateCalls atomic.Int64
}

func (s *spyReadOnlyStore) View(ctx context.Context, fn func(household.Reader) error) error {
	s.viewCalls.Add(1)
	return s.inner.View(ctx, fn)
}

func (s *spyReadOnlyStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	s.updateCalls.Add(1)
	return s.inner.Update(ctx, fn)
}

func (s *spyReadOnlyStore) Close() error {
	return s.inner.Close()
}

func openCharitableTestHousehold(t *testing.T, backend string) *planning.Household {
	t.Helper()
	var (
		h   *planning.Household
		err error
	)
	switch backend {
	case "memory":
		h, err = planning.WithStore(memory.New())
	case "sqlite":
		requireSQLite(t)
		h, err = planning.Open(t.Context(), filepath.Join(t.TempDir(), "charitable.sqlite"))
	default:
		t.Fatalf("unknown backend %q", backend)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func charitableMustParsePrice(t *testing.T, raw string) planning.UnitPrice {
	t.Helper()
	p, err := planning.ParseUnitPrice(raw)
	if err != nil {
		t.Fatalf("ParseUnitPrice(%q): %v", raw, err)
	}
	return p
}

func charitableMustParseQuoteTime(t *testing.T, date string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, date+"T20:00:00Z")
	if err != nil {
		t.Fatalf("parse quote time %q: %v", date, err)
	}
	return ts
}

func findCharitableStrategyResult(t *testing.T, res planning.CharitableGivingComparisonResult, id string) planning.CharitableStrategyResult {
	t.Helper()
	for _, s := range res.Strategies {
		if s.Strategy == id {
			return s
		}
	}
	t.Fatalf("strategy %q not found", id)
	return planning.CharitableStrategyResult{}
}

func findCharitableDiagnostic(diags []planning.CharitableHouseholdDiagnostic, scope, code, acctID, lotID string) (planning.CharitableHouseholdDiagnostic, bool) {
	for _, d := range diags {
		if d.Scope == scope && d.Code == code && d.AccountID == acctID && d.LotID == lotID {
			return d, true
		}
	}
	return planning.CharitableHouseholdDiagnostic{}, false
}

func assertHouseholdCharitableIdentities(t *testing.T, res planning.CharitableGivingComparisonResult) {
	t.Helper()
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete", res.Status)
	}
	if res.Baseline == nil {
		t.Fatal("baseline is nil")
	}
	for _, s := range res.Strategies {
		if !s.Eligible {
			if s.Rank != nil || s.IneligibleReason == "" {
				t.Fatalf("ineligible strategy %s malformed: %+v", s.Strategy, s)
			}
			continue
		}
		if s.TotalCharitableGiving != res.TotalCharitableTarget {
			t.Fatalf("strategy %s TotalCharitableGiving = %s, want %s", s.Strategy, s.TotalCharitableGiving, res.TotalCharitableTarget)
		}
		wantBenefit := s.CurrentTaxSavings.Cents() + s.IRMAASavings.Cents() + s.AvoidedCapitalGainsTax.Cents() + s.AvoidedEmbeddedIRATax.Cents()
		if s.TotalTaxBenefit.Cents() != wantBenefit {
			t.Fatalf("strategy %s TotalTaxBenefit = %s, want %s", s.Strategy, s.TotalTaxBenefit, planning.USDFromCents(wantBenefit))
		}
		if s.NetAfterTaxCost.Cents() != s.TotalCharitableGiving.Cents()-s.TotalTaxBenefit.Cents() {
			t.Fatalf("strategy %s NetAfterTaxCost = %s, want %s", s.Strategy, s.NetAfterTaxCost, planning.USDFromCents(s.TotalCharitableGiving.Cents()-s.TotalTaxBenefit.Cents()))
		}
	}
}

func TestHouseholdCompareCharitableGiving_CompleteValuationHighestGainRatioAndPartialSlicing(t *testing.T) {
	var baseline *planning.CharitableGivingComparisonResult

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := openCharitableTestHousehold(t, backend)

			// Account 1: lower gain-ratio VTI lot (20% gain), loss BND lot, break-even AGG lot, and settled USD cash.
			basisVTI := planning.USDFromCents(20000_00)
			basisBND := planning.USDFromCents(10000_00)
			basisAGG := planning.USDFromCents(5000_00)
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "brok-1",
					Name:        "Taxable One",
					Owners:      []string{"Alex"},
					Institution: "Example Brokerage",
					Kind:        "brokerage",
					AsOf:        "2026-06-10",
					Balance:     planning.KnownBalance(planning.USDFromCents(41000_00)),
					Holdings: []planning.InvestmentHolding{
						{
							Name:       "VTI",
							Symbol:     "VTI",
							AssetClass: "us_equity",
							Value:      planning.USDFromCents(25000_00),
							CostBasis:  &basisVTI,
							Lot:        &planning.BrokerageLot{ID: "lot-low", Acquired: "2022-01-10", Shares: 100},
						},
						{
							Name:       "BND",
							Symbol:     "BND",
							AssetClass: "us_equity",
							Value:      planning.USDFromCents(9500_00),
							CostBasis:  &basisBND,
							Lot:        &planning.BrokerageLot{ID: "lot-loss", Acquired: "2020-03-01", Shares: 100},
						},
						{
							Name:       "AGG",
							Symbol:     "AGG",
							AssetClass: "us_equity",
							Value:      planning.USDFromCents(5000_00),
							CostBasis:  &basisAGG,
							Lot:        &planning.BrokerageLot{ID: "lot-even", Acquired: "2020-03-01", Shares: 50},
						},
						{
							Name:       "Settled Cash",
							AssetClass: "cash",
							Value:      planning.USDFromCents(1500_00),
						},
					},
				},
			}); err != nil {
				t.Fatal(err)
			}

			// Account 2: higher gain-ratio QQQ lot (80% gain).
			basisQQQ := planning.USDFromCents(10000_00)
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "brok-2",
					Name:        "Taxable Two",
					Owners:      []string{"Alex"},
					Institution: "Example Brokerage",
					Kind:        "brokerage",
					AsOf:        "2026-06-15",
					Balance:     planning.KnownBalance(planning.USDFromCents(50000_00)),
					Holdings: []planning.InvestmentHolding{
						{
							Name:       "QQQ",
							Symbol:     "QQQ",
							AssetClass: "us_equity",
							Value:      planning.USDFromCents(50000_00),
							CostBasis:  &basisQQQ,
							Lot:        &planning.BrokerageLot{ID: "lot-high", Acquired: "2021-05-01", Shares: 100},
						},
					},
				},
			}); err != nil {
				t.Fatal(err)
			}

			// Account 3: archived brokerage account whose lot must be strictly excluded.
			basisArch := planning.USDFromCents(1000_00)
			archSaved, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "brok-arch",
					Name:        "Old Brokerage",
					Owners:      []string{"Alex"},
					Institution: "Example Brokerage",
					Kind:        "brokerage",
					AsOf:        "2026-06-01",
					Balance:     planning.KnownBalance(planning.USDFromCents(20000_00)),
					Holdings: []planning.InvestmentHolding{
						{
							Name:       "QQQ",
							Symbol:     "QQQ",
							AssetClass: "us_equity",
							Value:      planning.USDFromCents(20000_00),
							CostBasis:  &basisArch,
							Lot:        &planning.BrokerageLot{ID: "lot-arch", Acquired: "2019-01-01", Shares: 40},
						},
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveInvestmentAccount(ctx, "brok-arch", archSaved.Revision); err != nil {
				t.Fatal(err)
			}

			// Non-brokerage IRA account must be ignored by brokerage lot scan.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "ira-ignored",
					Name:        "Traditional IRA",
					Owners:      []string{"Alex"},
					Institution: "Example Custodian",
					Kind:        "traditional-ira",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(planning.USDFromCents(100000_00)),
				},
			}); err != nil {
				t.Fatal(err)
			}

			// Save exact same-day quotes on 2026-06-15.
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
				{Symbol: "VTI", Price: charitableMustParsePrice(t, "250.00"), AsOf: charitableMustParseQuoteTime(t, "2026-06-15"), Source: "test"},
				{Symbol: "QQQ", Price: charitableMustParsePrice(t, "500.00"), AsOf: charitableMustParseQuoteTime(t, "2026-06-15"), Source: "test"},
				{Symbol: "BND", Price: charitableMustParsePrice(t, "95.00"), AsOf: charitableMustParseQuoteTime(t, "2026-06-15"), Source: "test"},
				{Symbol: "AGG", Price: charitableMustParsePrice(t, "100.00"), AsOf: charitableMustParseQuoteTime(t, "2026-06-15"), Source: "test"},
			}); err != nil {
				t.Fatal(err)
			}

			includeLots := true
			zero := 0
			req := planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:             2026,
				Years:                         2,
				BunchYears:                    2,
				FilingStatus:                  "single",
				TaxpayerBirthDates:            []string{"1981-04-10"},
				AnnualGiving:                  planning.USDFromCents(30000_00),
				OrdinaryIncome:                planning.USDFromCents(250000_00),
				OtherItemizedDeductions:       planning.USDFromCents(10000_00),
				MedicareEnrollees:             &zero,
				AsOf:                          "2026-06-15",
				IncludeHouseholdBrokerageLots: &includeLots,
			}

			res, err := h.CompareCharitableGiving(ctx, req)
			if err != nil {
				t.Fatalf("CompareCharitableGiving: %v", err)
			}
			assertHouseholdCharitableIdentities(t, res)

			if res.HouseholdValuation == nil {
				t.Fatal("HouseholdValuation is nil")
			}
			if res.HouseholdValuation.AsOf != "2026-06-15" {
				t.Fatalf("AsOf = %q, want 2026-06-15", res.HouseholdValuation.AsOf)
			}
			if res.HouseholdValuation.ValuationStatus != "complete" {
				t.Fatalf("ValuationStatus = %q, want complete (diags=%+v)", res.HouseholdValuation.ValuationStatus, res.HouseholdValuation.Diagnostics)
			}
			fmv, known := res.HouseholdValuation.EligibleAppreciatedFMV.Value()
			if !known || fmv != planning.USDFromCents(75000_00) {
				t.Fatalf("EligibleAppreciatedFMV = (%s, known=%v), want (75000.00, true)", fmv, known)
			}
			if _, ok := findCharitableDiagnostic(res.HouseholdValuation.Diagnostics, "account", "archived_account", "brok-arch", ""); !ok {
				t.Fatalf("expected archived_account diagnostic for brok-arch; got %+v", res.HouseholdValuation.Diagnostics)
			}
			if _, ok := findCharitableDiagnostic(res.HouseholdValuation.Diagnostics, "lot", "loss_lot_excluded", "brok-1", "lot-loss"); !ok {
				t.Fatalf("expected loss_lot_excluded diagnostic for lot-loss; got %+v", res.HouseholdValuation.Diagnostics)
			}
			if _, ok := findCharitableDiagnostic(res.HouseholdValuation.Diagnostics, "lot", "loss_lot_excluded", "brok-1", "lot-even"); !ok {
				t.Fatalf("expected loss_lot_excluded diagnostic for lot-even; got %+v", res.HouseholdValuation.Diagnostics)
			}

			// Verify highest-gain-ratio selection & proportional partial-lot slicing on appreciated_lots.
			lotsStrat := findCharitableStrategyResult(t, res, planning.CharitableStrategyAppreciatedLots)
			if !lotsStrat.Eligible {
				t.Fatalf("appreciated_lots unexpectedly ineligible: %+v", lotsStrat)
			}
			if len(lotsStrat.Years[0].SelectedLots) != 1 {
				t.Fatalf("Year 0 selectedLots = %+v, want 1 sliced lot", lotsStrat.Years[0].SelectedLots)
			}
			y0Lot := lotsStrat.Years[0].SelectedLots[0]
			if y0Lot.AccountID != "brok-2" || y0Lot.LotID != "lot-high" || !y0Lot.Partial {
				t.Fatalf("Year 0 lot = %+v, want brok-2/lot-high partial=true", y0Lot)
			}
			if y0Lot.MarketValue != planning.USDFromCents(30000_00) || y0Lot.CostBasis != planning.USDFromCents(6000_00) || y0Lot.UnrealizedGain != planning.USDFromCents(24000_00) {
				t.Fatalf("Year 0 lot amounts = %+v, want FMV=30000.00 basis=6000.00 gain=24000.00", y0Lot)
			}
			if y0Lot.Shares == nil || y0Lot.Shares.String() != "60" {
				t.Fatalf("Year 0 lot shares = %v, want 60", y0Lot.Shares)
			}

			// Year 1 consumes remaining 40 shares of lot-high ($20,000) + 40 shares of lot-low ($10,000).
			if len(lotsStrat.Years[1].SelectedLots) != 2 {
				t.Fatalf("Year 1 selectedLots = %+v, want 2 lots", lotsStrat.Years[1].SelectedLots)
			}
			y1High, y1Low := lotsStrat.Years[1].SelectedLots[0], lotsStrat.Years[1].SelectedLots[1]
			if y1High.AccountID != "brok-2" || y1High.LotID != "lot-high" || y1High.MarketValue != planning.USDFromCents(20000_00) || y1High.Shares.String() != "40" || !y1High.Partial {
				t.Fatalf("Year 1 first lot = %+v, want remaining 40 shares ($20,000) of brok-2/lot-high", y1High)
			}
			if y1Low.AccountID != "brok-1" || y1Low.LotID != "lot-low" || y1Low.MarketValue != planning.USDFromCents(10000_00) || y1Low.CostBasis != planning.USDFromCents(8000_00) || y1Low.Shares.String() != "40" || !y1Low.Partial {
				t.Fatalf("Year 1 second lot = %+v, want 40 shares ($10,000 FMV / $8,000 basis) of brok-1/lot-low", y1Low)
			}

			// Verify explicit brokerageAccountIds filter restricts to brok-1 only ($25,000 eligible FMV).
			reqFiltered := req
			reqFiltered.IncludeHouseholdBrokerageLots = nil
			reqFiltered.BrokerageAccountIDs = []string{"brok-1"}
			resFiltered, err := h.CompareCharitableGiving(ctx, reqFiltered)
			if err != nil {
				t.Fatalf("CompareCharitableGiving(filtered): %v", err)
			}
			filteredFMV, filteredKnown := resFiltered.HouseholdValuation.EligibleAppreciatedFMV.Value()
			if !filteredKnown || filteredFMV != planning.USDFromCents(25000_00) {
				t.Fatalf("filtered EligibleAppreciatedFMV = (%s, known=%v), want (25000.00, true)", filteredFMV, filteredKnown)
			}

			if baseline == nil {
				copied := res
				baseline = &copied
			} else if !reflect.DeepEqual(*baseline, res) {
				t.Fatalf("backend %s result diverged from memory baseline", backend)
			}
		})
	}
}

func TestHouseholdCompareCharitableGiving_CaseF3_ExactOneYearLotBoundary(t *testing.T) {
	ctx := t.Context()
	h := openCharitableTestHousehold(t, "memory")

	// Case F3: asOf = 2026-06-15
	// - acquired 2025-06-15 (exact 1 year) -> short_term_lot_excluded
	// - acquired 2025-06-14 (1 year + 1 day) -> eligible LTCG
	// - inherited lot acquired 2026-01-10 (IRC §1223(9)) -> eligible LTCG
	basis := planning.USDFromCents(10000_00)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "brok-f3",
			Name:        "Boundary Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(60000_00)),
			Holdings: []planning.InvestmentHolding{
				{
					Name:       "VTI Short Boundary",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(20000_00),
					CostBasis:  &basis,
					Lot:        &planning.BrokerageLot{ID: "lot-2025-06-15", Acquired: "2025-06-15", Shares: 100},
				},
				{
					Name:       "VTI Long Boundary",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(20000_00),
					CostBasis:  &basis,
					Lot:        &planning.BrokerageLot{ID: "lot-2025-06-14", Acquired: "2025-06-14", Shares: 100},
				},
				{
					Name:       "VTI Inherited",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(20000_00),
					CostBasis:  &basis,
					Lot:        &planning.BrokerageLot{ID: "lot-inherited", Acquired: "2026-01-10", AcquisitionType: planning.BrokerageInherited, Shares: 100},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "VTI", Price: charitableMustParsePrice(t, "200.00"), AsOf: charitableMustParseQuoteTime(t, "2026-06-15"), Source: "test"},
	}); err != nil {
		t.Fatal(err)
	}

	includeLots := true
	zero := 0
	res, err := h.CompareCharitableGiving(ctx, planning.CharitableGivingComparisonRequest{
		FirstCalendarYear:             2026,
		Years:                         1,
		FilingStatus:                  "single",
		TaxpayerBirthDates:            []string{"1980-01-01"},
		AnnualGiving:                  planning.USDFromCents(20000_00),
		OrdinaryIncome:                planning.USDFromCents(200000_00),
		MedicareEnrollees:             &zero,
		AsOf:                          "2026-06-15",
		IncludeHouseholdBrokerageLots: &includeLots,
	})
	if err != nil {
		t.Fatalf("CompareCharitableGiving(Case F3): %v", err)
	}
	assertHouseholdCharitableIdentities(t, res)

	if res.HouseholdValuation.ValuationStatus != "complete" {
		t.Fatalf("ValuationStatus = %q, want complete", res.HouseholdValuation.ValuationStatus)
	}
	fmv, known := res.HouseholdValuation.EligibleAppreciatedFMV.Value()
	if !known || fmv != planning.USDFromCents(40000_00) {
		t.Fatalf("EligibleAppreciatedFMV = (%s, known=%v), want (40000.00, true)", fmv, known)
	}
	if _, ok := findCharitableDiagnostic(res.HouseholdValuation.Diagnostics, "lot", "short_term_lot_excluded", "brok-f3", "lot-2025-06-15"); !ok {
		t.Fatalf("expected short_term_lot_excluded for lot-2025-06-15; got %+v", res.HouseholdValuation.Diagnostics)
	}
	lotsStrat := findCharitableStrategyResult(t, res, planning.CharitableStrategyAppreciatedLots)
	if !lotsStrat.Eligible || len(lotsStrat.Years[0].SelectedLots) != 1 {
		t.Fatalf("appreciated_lots = %+v", lotsStrat)
	}
	if lotsStrat.Years[0].SelectedLots[0].LotID != "lot-2025-06-14" {
		t.Fatalf("selected lot = %q, want lot-2025-06-14 (oldest acquired among tied gain ratio)", lotsStrat.Years[0].SelectedLots[0].LotID)
	}
}

// Regression for PR #606 review 2 finding 3: an appreciated wash-sale
// replacement lot with IRC §1223(3) tacked holdingPeriodStart strictly > 1 year
// before asOf qualifies for charitable giving in both household valuation and
// gift lot selection, while keeping its actual purchase date for reporting and
// tie-breaking.
func TestHouseholdCompareCharitableGiving_TackedWashSaleReplacementLotEligibility(t *testing.T) {
	ctx := t.Context()
	h := openCharitableTestHousehold(t, "memory")

	// asOf = 2026-06-15, VTI @ $200.00:
	// - lot-short-boundary:        acquired 2025-06-15 (exact 1 yr) -> short_term_lot_excluded
	// - lot-tacked-short-boundary: acquired 2026-06-01, holdingPeriodStart 2025-06-15 (exact 1 yr tacked) -> short_term_lot_excluded
	// - lot-tacked-long:           acquired 2026-06-01, holdingPeriodStart 2025-06-14 (1 yr + 1 day tacked) -> eligible LTCG ($20,000)
	// - lot-inherited:             acquired 2026-01-10, inherited (IRC §1223(9)) -> eligible LTCG ($20,000)
	basis := planning.USDFromCents(10000_00)
	washAdj := planning.USDFromCents(2000_00)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "brok-tacked",
			Name:        "Tacked Boundary Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(80000_00)),
			Holdings: []planning.InvestmentHolding{
				{
					Name:       "VTI Short Boundary",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(20000_00),
					CostBasis:  &basis,
					Lot:        &planning.BrokerageLot{ID: "lot-short-boundary", Acquired: "2025-06-15", Shares: 100},
				},
				{
					Name:       "VTI Tacked Short Boundary",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(20000_00),
					CostBasis:  &basis,
					Lot:        &planning.BrokerageLot{ID: "lot-tacked-short-boundary", Acquired: "2026-06-01", HoldingPeriodStart: "2025-06-15", Shares: 100},
				},
				{
					Name:       "VTI Tacked Long",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(20000_00),
					CostBasis:  &basis,
					Lot:        &planning.BrokerageLot{ID: "lot-tacked-long", Acquired: "2026-06-01", HoldingPeriodStart: "2025-06-14", WashSaleBasisAdjustment: &washAdj, Shares: 100},
				},
				{
					Name:       "VTI Inherited",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(20000_00),
					CostBasis:  &basis,
					Lot:        &planning.BrokerageLot{ID: "lot-inherited", Acquired: "2026-01-10", AcquisitionType: planning.BrokerageInherited, Shares: 100},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "VTI", Price: charitableMustParsePrice(t, "200.00"), AsOf: charitableMustParseQuoteTime(t, "2026-06-15"), Source: "test"},
	}); err != nil {
		t.Fatal(err)
	}

	includeLots := true
	zero := 0
	// 1. With $40,000 target, both lot-inherited and lot-tacked-long are eligible and selected,
	// ordered by actual purchase date (2026-01-10 before 2026-06-01) when gain ratios tie, and
	// lot-tacked-long reports its actual purchase date (2026-06-01).
	resBoth, err := h.CompareCharitableGiving(ctx, planning.CharitableGivingComparisonRequest{
		FirstCalendarYear:             2026,
		Years:                         1,
		FilingStatus:                  "single",
		TaxpayerBirthDates:            []string{"1980-01-01"},
		AnnualGiving:                  planning.USDFromCents(40000_00),
		OrdinaryIncome:                planning.USDFromCents(200000_00),
		MedicareEnrollees:             &zero,
		AsOf:                          "2026-06-15",
		IncludeHouseholdBrokerageLots: &includeLots,
	})
	if err != nil {
		t.Fatalf("CompareCharitableGiving(tacked both): %v", err)
	}
	assertHouseholdCharitableIdentities(t, resBoth)
	if resBoth.HouseholdValuation.ValuationStatus != "complete" {
		t.Fatalf("ValuationStatus = %q, want complete", resBoth.HouseholdValuation.ValuationStatus)
	}
	fmv, known := resBoth.HouseholdValuation.EligibleAppreciatedFMV.Value()
	if !known || fmv != planning.USDFromCents(40000_00) {
		t.Fatalf("EligibleAppreciatedFMV = (%s, known=%v), want (40000.00, true)", fmv, known)
	}
	if _, ok := findCharitableDiagnostic(resBoth.HouseholdValuation.Diagnostics, "lot", "short_term_lot_excluded", "brok-tacked", "lot-short-boundary"); !ok {
		t.Fatalf("expected short_term_lot_excluded for lot-short-boundary; got %+v", resBoth.HouseholdValuation.Diagnostics)
	}
	if _, ok := findCharitableDiagnostic(resBoth.HouseholdValuation.Diagnostics, "lot", "short_term_lot_excluded", "brok-tacked", "lot-tacked-short-boundary"); !ok {
		t.Fatalf("expected short_term_lot_excluded for lot-tacked-short-boundary; got %+v", resBoth.HouseholdValuation.Diagnostics)
	}
	lotsStrat := findCharitableStrategyResult(t, resBoth, planning.CharitableStrategyAppreciatedLots)
	if !lotsStrat.Eligible || len(lotsStrat.Years[0].SelectedLots) != 2 {
		t.Fatalf("appreciated_lots = %+v, want 2 selected lots", lotsStrat)
	}
	if lotsStrat.Years[0].SelectedLots[0].LotID != "lot-inherited" || lotsStrat.Years[0].SelectedLots[0].Acquired != "2026-01-10" {
		t.Fatalf("first selected lot = %+v, want lot-inherited acquired 2026-01-10 (actual purchase date tie-breaker)", lotsStrat.Years[0].SelectedLots[0])
	}
	if lotsStrat.Years[0].SelectedLots[1].LotID != "lot-tacked-long" || lotsStrat.Years[0].SelectedLots[1].Acquired != "2026-06-01" {
		t.Fatalf("second selected lot = %+v, want lot-tacked-long acquired 2026-06-01", lotsStrat.Years[0].SelectedLots[1])
	}

	// 2. With $20,000 target and tied gain ratio, actual purchase date tie-breaking picks lot-inherited first.
	resTied, err := h.CompareCharitableGiving(ctx, planning.CharitableGivingComparisonRequest{
		FirstCalendarYear:             2026,
		Years:                         1,
		FilingStatus:                  "single",
		TaxpayerBirthDates:            []string{"1980-01-01"},
		AnnualGiving:                  planning.USDFromCents(20000_00),
		OrdinaryIncome:                planning.USDFromCents(200000_00),
		MedicareEnrollees:             &zero,
		AsOf:                          "2026-06-15",
		IncludeHouseholdBrokerageLots: &includeLots,
	})
	if err != nil {
		t.Fatalf("CompareCharitableGiving(tacked tied): %v", err)
	}
	tiedStrat := findCharitableStrategyResult(t, resTied, planning.CharitableStrategyAppreciatedLots)
	if !tiedStrat.Eligible || len(tiedStrat.Years[0].SelectedLots) != 1 || tiedStrat.Years[0].SelectedLots[0].LotID != "lot-inherited" {
		t.Fatalf("tied selection = %+v, want lot-inherited first by actual purchase date", tiedStrat.Years[0].SelectedLots)
	}
}

func TestHouseholdCompareCharitableGiving_IncompleteQuoteAndBasisDiagnostics(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(t *testing.T, h *planning.Household)
		wantScope string
		wantCode  string
		wantLotID string
	}{
		{
			name: "missing_quote",
			setup: func(t *testing.T, h *planning.Household) {
				basis := planning.USDFromCents(10000_00)
				if _, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
					Account: planning.InvestmentAccount{
						ID:          "brok-1",
						Name:        "Taxable",
						Owners:      []string{"Alex"},
						Institution: "Example",
						Kind:        "brokerage",
						AsOf:        "2026-06-15",
						Balance:     planning.KnownBalance(planning.USDFromCents(20000_00)),
						Holdings: []planning.InvestmentHolding{
							{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(20000_00), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-1", Acquired: "2020-01-01", Shares: 100}},
						},
					},
				}); err != nil {
					t.Fatal(err)
				}
			},
			wantScope: "quote",
			wantCode:  "missing_quote",
			wantLotID: "lot-1",
		},
		{
			name: "stale_quote",
			setup: func(t *testing.T, h *planning.Household) {
				basis := planning.USDFromCents(10000_00)
				if _, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
					Account: planning.InvestmentAccount{
						ID:          "brok-1",
						Name:        "Taxable",
						Owners:      []string{"Alex"},
						Institution: "Example",
						Kind:        "brokerage",
						AsOf:        "2026-06-15",
						Balance:     planning.KnownBalance(planning.USDFromCents(20000_00)),
						Holdings: []planning.InvestmentHolding{
							{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(20000_00), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-1", Acquired: "2020-01-01", Shares: 100}},
						},
					},
				}); err != nil {
					t.Fatal(err)
				}
				if _, err := h.SaveQuotes(t.Context(), []planning.QuoteObservation{
					{Symbol: "VTI", Price: charitableMustParsePrice(t, "200.00"), AsOf: charitableMustParseQuoteTime(t, "2026-06-14"), Source: "test"},
				}); err != nil {
					t.Fatal(err)
				}
			},
			wantScope: "quote",
			wantCode:  "stale_quote",
			wantLotID: "lot-1",
		},
		{
			name: "future_quote",
			setup: func(t *testing.T, h *planning.Household) {
				basis := planning.USDFromCents(10000_00)
				if _, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
					Account: planning.InvestmentAccount{
						ID:          "brok-1",
						Name:        "Taxable",
						Owners:      []string{"Alex"},
						Institution: "Example",
						Kind:        "brokerage",
						AsOf:        "2026-06-15",
						Balance:     planning.KnownBalance(planning.USDFromCents(20000_00)),
						Holdings: []planning.InvestmentHolding{
							{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(20000_00), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-1", Acquired: "2020-01-01", Shares: 100}},
						},
					},
				}); err != nil {
					t.Fatal(err)
				}
				if _, err := h.SaveQuotes(t.Context(), []planning.QuoteObservation{
					{Symbol: "VTI", Price: charitableMustParsePrice(t, "200.00"), AsOf: charitableMustParseQuoteTime(t, "2026-06-16"), Source: "test"},
				}); err != nil {
					t.Fatal(err)
				}
			},
			wantScope: "quote",
			wantCode:  "future_quote",
			wantLotID: "lot-1",
		},
		{
			name: "missing_cost_basis",
			setup: func(t *testing.T, h *planning.Household) {
				if _, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
					Account: planning.InvestmentAccount{
						ID:          "brok-1",
						Name:        "Taxable",
						Owners:      []string{"Alex"},
						Institution: "Example",
						Kind:        "brokerage",
						AsOf:        "2026-06-15",
						Balance:     planning.KnownBalance(planning.USDFromCents(20000_00)),
						Holdings: []planning.InvestmentHolding{
							{Name: "VTI Statement Line", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(20000_00)},
						},
					},
				}); err != nil {
					t.Fatal(err)
				}
			},
			wantScope: "lot",
			wantCode:  "missing_cost_basis",
			wantLotID: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			h := openCharitableTestHousehold(t, "memory")
			tc.setup(t, h)

			includeLots := true
			zero := 0
			res, err := h.CompareCharitableGiving(ctx, planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:             2026,
				Years:                         1,
				FilingStatus:                  "single",
				TaxpayerBirthDates:            []string{"1980-01-01"},
				AnnualGiving:                  planning.USDFromCents(10000_00),
				OrdinaryIncome:                planning.USDFromCents(150000_00),
				MedicareEnrollees:             &zero,
				AsOf:                          "2026-06-15",
				IncludeHouseholdBrokerageLots: &includeLots,
			})
			if err != nil {
				t.Fatalf("CompareCharitableGiving(%s): %v", tc.name, err)
			}
			assertHouseholdCharitableIdentities(t, res)

			if res.HouseholdValuation == nil {
				t.Fatal("HouseholdValuation is nil")
			}
			if res.HouseholdValuation.ValuationStatus != "incomplete" {
				t.Fatalf("ValuationStatus = %q, want incomplete", res.HouseholdValuation.ValuationStatus)
			}
			if _, known := res.HouseholdValuation.EligibleAppreciatedFMV.Value(); known {
				t.Fatalf("EligibleAppreciatedFMV.Known = true, want false when valuationStatus=incomplete")
			}
			if _, ok := findCharitableDiagnostic(res.HouseholdValuation.Diagnostics, tc.wantScope, tc.wantCode, "brok-1", tc.wantLotID); !ok {
				t.Fatalf("expected diagnostic (%s, %s, brok-1, %q); got %+v", tc.wantScope, tc.wantCode, tc.wantLotID, res.HouseholdValuation.Diagnostics)
			}
			// Never fabricates quotes: appreciated_lots must be ineligible when zero lots could be valued.
			lotsStrat := findCharitableStrategyResult(t, res, planning.CharitableStrategyAppreciatedLots)
			if lotsStrat.Eligible || lotsStrat.IneligibleReason != planning.CharitableIneligibleNoAppreciatedLots {
				t.Fatalf("appreciated_lots = %+v, want ineligible (%s)", lotsStrat, planning.CharitableIneligibleNoAppreciatedLots)
			}
		})
	}
}

func TestHouseholdCompareCharitableGiving_IRAAndScenarioHydration(t *testing.T) {
	ctx := t.Context()
	h := openCharitableTestHousehold(t, "memory")

	// Case A scenario: MFJ, both born 1953-06-15, $500,000 IRA.
	plan := baseRMDTestPlan(t)
	plan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusMarriedJoint,
		OtherOrdinaryIncome: planning.USDFromCents(180000_00),
		SeniorDeductions: &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{"1953-06-15", "1953-06-15"},
		},
		Accounts: []planning.HouseholdIRA{
			{
				ID:                   rmdStrPtr("ira-case-a"),
				OwnerID:              rmdStrPtr("Alex"),
				BirthYear:            1953,
				PriorDecemberBalance: planning.USDFromCents(500000_00),
				AnnualReturn:         0,
			},
		},
	}
	if _, err := h.CreateScenario(ctx, "case-a", plan); err != nil {
		t.Fatal(err)
	}

	// 1. Scenario-only hydration (omitting filingStatus, taxpayerBirthDates, traditionalIras).
	zero := 0
	includeRMD := true
	resScen, err := h.CompareCharitableGiving(ctx, planning.CharitableGivingComparisonRequest{
		FirstCalendarYear:          2026,
		Years:                      3,
		BunchYears:                 3,
		AnnualGiving:               planning.USDFromCents(10000_00),
		OrdinaryIncome:             planning.USDFromCents(200000_00),
		OtherItemizedDeductions:    planning.USDFromCents(18000_00),
		MedicareEnrollees:          &zero,
		IncludeRMDInOrdinaryIncome: &includeRMD,
		ScenarioID:                 "case-a",
	})
	if err != nil {
		t.Fatalf("CompareCharitableGiving(scenario-only): %v", err)
	}
	assertHouseholdCharitableIdentities(t, resScen)

	if resScen.FilingStatus != "married_joint" {
		t.Fatalf("FilingStatus = %q, want married_joint", resScen.FilingStatus)
	}
	if resScen.HouseholdValuation == nil || resScen.HouseholdValuation.ValuationStatus != "not_requested" || resScen.HouseholdValuation.HydratedIRACount != 1 {
		t.Fatalf("HouseholdValuation = %+v, want not_requested + hydratedIraCount=1", resScen.HouseholdValuation)
	}
	if resScen.RecommendedStrategy != planning.CharitableStrategyQCD {
		t.Fatalf("RecommendedStrategy = %q, want qcd", resScen.RecommendedStrategy)
	}
	qcd := findCharitableStrategyResult(t, resScen, planning.CharitableStrategyQCD)
	if qcd.CurrentTaxSavings != planning.USDFromCents(7392_00) {
		t.Fatalf("Case A hydrated QCD currentTaxSavings = %s, want 7392.00", qcd.CurrentTaxSavings)
	}
	if qcd.Years[0].RMDRequired != planning.USDFromCents(18867_92) {
		t.Fatalf("Case A hydrated Yr1 RMD = %s, want 18867.92", qcd.Years[0].RMDRequired)
	}

	// 2. Multi-owner MFJ iraAccountIds + scenarioId: authoritative 2025-12-31 balances override scenario balances.
	mfjPlan := baseRMDTestPlan(t)
	mfjPlan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusMarriedJoint,
		OtherOrdinaryIncome: planning.USDFromCents(250000_00),
		SeniorDeductions: &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{"1952-03-10", "1953-08-20"},
		},
		Accounts: []planning.HouseholdIRA{
			{
				ID:                   rmdStrPtr("ira-alex"),
				OwnerID:              rmdStrPtr("Alex"),
				BirthYear:            1952,
				PriorDecemberBalance: planning.USDFromCents(100000_00),
				AnnualReturn:         0.04,
			},
			{
				ID:                   rmdStrPtr("ira-blair"),
				OwnerID:              rmdStrPtr("Blair"),
				BirthYear:            1953,
				PriorDecemberBalance: planning.USDFromCents(100000_00),
				AnnualReturn:         0.04,
			},
		},
	}
	if _, err := h.CreateScenario(ctx, "mfj-retire", mfjPlan); err != nil {
		t.Fatal(err)
	}
	// Save initial 2025-12-31 valuation, newer 2026-06-01 valuation, and backdated 2025-12-31 correction ($500,000).
	revA1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "ira-alex",
			Name:        "Alex Traditional IRA",
			Owners:      []string{"Alex"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(450000_00)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	revA2, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: revA1.Revision,
		Account: planning.InvestmentAccount{
			ID:          "ira-alex",
			Name:        "Alex Traditional IRA",
			Owners:      []string{"Alex"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2026-06-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(520000_00)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: revA2.Revision,
		Account: planning.InvestmentAccount{
			ID:          "ira-alex",
			Name:        "Alex Traditional IRA",
			Owners:      []string{"Alex"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(500000_00)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "ira-blair",
			Name:        "Blair Traditional IRA",
			Owners:      []string{"Blair"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(500000_00)),
		},
	}); err != nil {
		t.Fatal(err)
	}

	resMFJ, err := h.CompareCharitableGiving(ctx, planning.CharitableGivingComparisonRequest{
		FirstCalendarYear: 2026,
		Years:             1,
		AnnualGiving:      planning.USDFromCents(250000_00),
		OrdinaryIncome:    planning.USDFromCents(300000_00),
		MedicareEnrollees: &zero,
		IRAAccountIDs:     []string{"ira-alex", "ira-blair"},
		ScenarioID:        "mfj-retire",
	})
	if err != nil {
		t.Fatalf("CompareCharitableGiving(mfj iraAccountIds+scenarioId): %v", err)
	}
	assertHouseholdCharitableIdentities(t, resMFJ)
	if resMFJ.HouseholdValuation.HydratedIRACount != 2 {
		t.Fatalf("HydratedIRACount = %d, want 2", resMFJ.HouseholdValuation.HydratedIRACount)
	}
	qcdMFJ := findCharitableStrategyResult(t, resMFJ, planning.CharitableStrategyQCD)
	if qcdMFJ.TotalQCDGiven != planning.USDFromCents(222000_00) || qcdMFJ.TotalCashGiven != planning.USDFromCents(28000_00) {
		t.Fatalf("MFJ per-owner QCD cap = (%s QCD, %s cash), want (222000.00, 28000.00)", qcdMFJ.TotalQCDGiven, qcdMFJ.TotalCashGiven)
	}
	// Backdated $500k Alex (age 74 -> divisor 25.5 -> $19,607.84) + $500k Blair (age 73 -> divisor 26.5 -> $18,867.92) = $38,475.76.
	if qcdMFJ.Years[0].RMDRequired != planning.USDFromCents(38475_76) {
		t.Fatalf("MFJ hydrated RMDRequired = %s, want 38475.76", qcdMFJ.Years[0].RMDRequired)
	}

	// 3. iraAccountIds without scenarioId (single owner + explicit taxpayerBirthDates).
	resIRAOnly, err := h.CompareCharitableGiving(ctx, planning.CharitableGivingComparisonRequest{
		FirstCalendarYear:  2026,
		Years:              1,
		FilingStatus:       "single",
		TaxpayerBirthDates: []string{"1952-03-10"},
		AnnualGiving:       planning.USDFromCents(10000_00),
		OrdinaryIncome:     planning.USDFromCents(100000_00),
		MedicareEnrollees:  &zero,
		IRAAccountIDs:      []string{"ira-alex"},
	})
	if err != nil {
		t.Fatalf("CompareCharitableGiving(iraAccountIds only): %v", err)
	}
	assertHouseholdCharitableIdentities(t, resIRAOnly)
	if resIRAOnly.HouseholdValuation.HydratedIRACount != 1 || resIRAOnly.HouseholdValuation.ValuationStatus != "not_requested" {
		t.Fatalf("HouseholdValuation = %+v", resIRAOnly.HouseholdValuation)
	}
	if findCharitableStrategyResult(t, resIRAOnly, planning.CharitableStrategyQCD).TotalQCDGiven != planning.USDFromCents(10000_00) {
		t.Fatalf("iraAccountIds-only QCD failed to apply $10,000.00")
	}
}

func TestHouseholdCompareCharitableGiving_SingleReadOnlyTransactionAndZeroMutations(t *testing.T) {
	ctx := t.Context()
	spy := &spyReadOnlyStore{inner: memory.New()}
	h, err := planning.WithStore(spy)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Seed brokerage lot, quote, IRA, and scenario.
	basis := planning.USDFromCents(15000_00)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "brok-ro",
			Name:        "Taxable",
			Owners:      []string{"Alex"},
			Institution: "Example",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(40000_00)),
			Holdings: []planning.InvestmentHolding{
				{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(40000_00), CostBasis: &basis, Lot: &planning.BrokerageLot{ID: "lot-1", Acquired: "2020-01-15", Shares: 100}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "ira-ro",
			Name:        "IRA",
			Owners:      []string{"Alex"},
			Institution: "Example",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(300000_00)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "VTI", Price: charitableMustParsePrice(t, "400.00"), AsOf: charitableMustParseQuoteTime(t, "2026-06-15"), Source: "test"},
	}); err != nil {
		t.Fatal(err)
	}
	plan := baseRMDTestPlan(t)
	plan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusSingle,
		OtherOrdinaryIncome: planning.USDFromCents(120000_00),
		SeniorDeductions:    &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-01-15"}},
		Accounts: []planning.HouseholdIRA{
			{ID: rmdStrPtr("ira-ro"), OwnerID: rmdStrPtr("Alex"), BirthYear: 1953, PriorDecemberBalance: planning.USDFromCents(300000_00)},
		},
	}
	if _, err := h.CreateScenario(ctx, "ro-scen", plan); err != nil {
		t.Fatal(err)
	}

	beforeSummary, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Reset spy counters before the read-only hydration call.
	spy.viewCalls.Store(0)
	spy.updateCalls.Store(0)

	includeLots := true
	zero := 0
	res, err := h.CompareCharitableGiving(ctx, planning.CharitableGivingComparisonRequest{
		FirstCalendarYear:             2026,
		Years:                         2,
		AnnualGiving:                  planning.USDFromCents(10000_07),
		OrdinaryIncome:                planning.USDFromCents(150000_00),
		MedicareEnrollees:             &zero,
		AsOf:                          "2026-06-15",
		IncludeHouseholdBrokerageLots: &includeLots,
		IRAAccountIDs:                 []string{"ira-ro"},
		ScenarioID:                    "ro-scen",
	})
	if err != nil {
		t.Fatalf("CompareCharitableGiving(full hydration): %v", err)
	}
	assertHouseholdCharitableIdentities(t, res)

	if got := spy.viewCalls.Load(); got != 1 {
		t.Fatalf("h.db.View calls = %d, want exactly 1", got)
	}
	if got := spy.updateCalls.Load(); got != 0 {
		t.Fatalf("h.db.Update calls = %d, want 0 (read-only)", got)
	}

	afterSummary, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(beforeSummary, afterSummary) {
		t.Fatalf("household state mutated during read-only CompareCharitableGiving:\nbefore=%+v\nafter=%+v", beforeSummary, afterSummary)
	}

	// Inline-only request via *Household should not touch the store at all.
	spy.viewCalls.Store(0)
	spy.updateCalls.Store(0)
	resInline, err := h.CompareCharitableGiving(ctx, planning.CharitableGivingComparisonRequest{
		FirstCalendarYear: 2026,
		Years:             1,
		FilingStatus:      "single",
		AnnualGiving:      planning.USDFromCents(1500_00),
		OrdinaryIncome:    planning.USDFromCents(100000_00),
	})
	if err != nil {
		t.Fatalf("CompareCharitableGiving(inline via Household): %v", err)
	}
	if spy.viewCalls.Load() != 0 || spy.updateCalls.Load() != 0 {
		t.Fatalf("inline request touched store: view=%d update=%d", spy.viewCalls.Load(), spy.updateCalls.Load())
	}
	if resInline.HouseholdValuation != nil {
		t.Fatalf("inline request should omit HouseholdValuation, got %+v", resInline.HouseholdValuation)
	}
}

func TestHouseholdCompareCharitableGiving_ValidationErrors(t *testing.T) {
	ctx := t.Context()
	h := openCharitableTestHousehold(t, "memory")

	// Seed one brokerage account, one archived IRA, and one IRA without 2025-12-31 valuation.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "brok-ok",
			Name:        "Taxable",
			Owners:      []string{"Alex"},
			Institution: "Example",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(1000_00)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	archIRA, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "ira-archived",
			Name:        "Archived IRA",
			Owners:      []string{"Alex"},
			Institution: "Example",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(100000_00)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveInvestmentAccount(ctx, "ira-archived", archIRA.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "ira-wrong-date",
			Name:        "Wrong Date IRA",
			Owners:      []string{"Alex"},
			Institution: "Example",
			Kind:        "traditional-ira",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(100000_00)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "ira-ok",
			Name:        "Valid IRA",
			Owners:      []string{"Alex"},
			Institution: "Example",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(100000_00)),
		},
	}); err != nil {
		t.Fatal(err)
	}

	includeLots := true
	cases := []struct {
		name        string
		req         planning.CharitableGivingComparisonRequest
		wantPointer string
		wantErr     error
	}{
		{
			name: "inline_and_household_lots_exclusive",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:             2026,
				Years:                         1,
				FilingStatus:                  "single",
				AnnualGiving:                  planning.USDFromCents(5000_00),
				OrdinaryIncome:                planning.USDFromCents(100000_00),
				AsOf:                          "2026-06-15",
				IncludeHouseholdBrokerageLots: &includeLots,
				AppreciatedLots: []planning.CharitableAppreciatedLot{
					{ID: "inline-1", CostBasis: planning.USDFromCents(1000_00), MarketValue: planning.USDFromCents(5000_00)},
				},
			},
			wantPointer: "/appreciatedLots",
		},
		{
			name: "missing_asOf_for_brokerage_hydration",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:             2026,
				Years:                         1,
				FilingStatus:                  "single",
				AnnualGiving:                  planning.USDFromCents(5000_00),
				OrdinaryIncome:                planning.USDFromCents(100000_00),
				IncludeHouseholdBrokerageLots: &includeLots,
			},
			wantPointer: "/asOf",
		},
		{
			name: "missing_brokerage_account",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:   2026,
				Years:               1,
				FilingStatus:        "single",
				AnnualGiving:        planning.USDFromCents(5000_00),
				OrdinaryIncome:      planning.USDFromCents(100000_00),
				AsOf:                "2026-06-15",
				BrokerageAccountIDs: []string{"does-not-exist"},
			},
			wantPointer: "/brokerageAccountIds/0",
			wantErr:     household.ErrNotFound,
		},
		{
			name: "non_brokerage_in_brokerageAccountIds",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:   2026,
				Years:               1,
				FilingStatus:        "single",
				AnnualGiving:        planning.USDFromCents(5000_00),
				OrdinaryIncome:      planning.USDFromCents(100000_00),
				AsOf:                "2026-06-15",
				BrokerageAccountIDs: []string{"ira-wrong-date"},
			},
			wantPointer: "/brokerageAccountIds/0",
		},
		{
			name: "missing_ira_account",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:  2026,
				Years:              1,
				FilingStatus:       "single",
				TaxpayerBirthDates: []string{"1953-01-01"},
				AnnualGiving:       planning.USDFromCents(5000_00),
				OrdinaryIncome:     planning.USDFromCents(100000_00),
				IRAAccountIDs:      []string{"missing-ira"},
			},
			wantPointer: "/iraAccountIds/0",
			wantErr:     household.ErrNotFound,
		},
		{
			name: "non_ira_in_iraAccountIds",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:  2026,
				Years:              1,
				FilingStatus:       "single",
				TaxpayerBirthDates: []string{"1953-01-01"},
				AnnualGiving:       planning.USDFromCents(5000_00),
				OrdinaryIncome:     planning.USDFromCents(100000_00),
				IRAAccountIDs:      []string{"brok-ok"},
			},
			wantPointer: "/iraAccountIds/0",
		},
		{
			name: "archived_ira_in_iraAccountIds",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:  2026,
				Years:              1,
				FilingStatus:       "single",
				TaxpayerBirthDates: []string{"1953-01-01"},
				AnnualGiving:       planning.USDFromCents(5000_00),
				OrdinaryIncome:     planning.USDFromCents(100000_00),
				IRAAccountIDs:      []string{"ira-archived"},
			},
			wantPointer: "/iraAccountIds/0",
		},
		{
			name: "missing_prior_dec31_valuation_in_iraAccountIds",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:  2026,
				Years:              1,
				FilingStatus:       "single",
				TaxpayerBirthDates: []string{"1953-01-01"},
				AnnualGiving:       planning.USDFromCents(5000_00),
				OrdinaryIncome:     planning.USDFromCents(100000_00),
				IRAAccountIDs:      []string{"ira-wrong-date"},
			},
			wantPointer: "/iraAccountIds/0",
		},
		{
			name: "missing_scenario",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear: 2026,
				Years:             1,
				FilingStatus:      "single",
				AnnualGiving:      planning.USDFromCents(5000_00),
				OrdinaryIncome:    planning.USDFromCents(100000_00),
				ScenarioID:        "missing-scenario",
			},
			wantPointer: "/scenarioId",
			wantErr:     household.ErrNotFound,
		},
		{
			name: "duplicate_ira_id_between_iraAccountIds_and_inline",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:  2026,
				Years:              1,
				FilingStatus:       "single",
				TaxpayerBirthDates: []string{"1953-01-01"},
				AnnualGiving:       planning.USDFromCents(5000_00),
				OrdinaryIncome:     planning.USDFromCents(100000_00),
				IRAAccountIDs:      []string{"ira-ok"},
				TraditionalIRAs: []planning.CharitableTraditionalIRA{
					{ID: "ira-ok", OwnerBirthDate: "1953-01-01", PriorDecemberBalance: planning.USDFromCents(100000_00)},
				},
			},
			wantPointer: "/iraAccountIds/0",
		},
		{
			name: "inline_ira_validation_preserves_index_with_iraAccountIds",
			req: planning.CharitableGivingComparisonRequest{
				FirstCalendarYear:  2026,
				Years:              1,
				FilingStatus:       "single",
				TaxpayerBirthDates: []string{"1953-01-01"},
				AnnualGiving:       planning.USDFromCents(5000_00),
				OrdinaryIncome:     planning.USDFromCents(100000_00),
				IRAAccountIDs:      []string{"ira-ok"},
				TraditionalIRAs: []planning.CharitableTraditionalIRA{
					{ID: "inline-bad", OwnerBirthDate: "not-a-date", PriorDecemberBalance: planning.USDFromCents(100000_00)},
				},
			},
			wantPointer: "/traditionalIras/0/ownerBirthDate",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.CompareCharitableGiving(ctx, tc.req)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != tc.wantPointer {
				t.Fatalf("pointer = (%q, %v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want errors.Is(%v)", err, tc.wantErr)
			}
		})
	}
}

func TestHouseholdCompareCharitableGiving_MixedValuedAndMissingQuoteIncomplete(t *testing.T) {
	ctx := t.Context()
	h := openCharitableTestHousehold(t, "memory")

	basisVTI := planning.USDFromCents(10000_00)
	basisQQQ := planning.USDFromCents(10000_00)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "brok-mixed",
			Name:        "Mixed Quotes Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(45000_00)),
			Holdings: []planning.InvestmentHolding{
				{
					Name:       "VTI Valued",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(25000_00),
					CostBasis:  &basisVTI,
					Lot:        &planning.BrokerageLot{ID: "lot-vti", Acquired: "2020-01-01", Shares: 100},
				},
				{
					Name:       "QQQ Unquoted",
					Symbol:     "QQQ",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(20000_00),
					CostBasis:  &basisQQQ,
					Lot:        &planning.BrokerageLot{ID: "lot-qqq", Acquired: "2020-01-01", Shares: 40},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "VTI", Price: charitableMustParsePrice(t, "250.00"), AsOf: charitableMustParseQuoteTime(t, "2026-06-15"), Source: "test"},
	}); err != nil {
		t.Fatal(err)
	}

	includeLots := true
	zero := 0
	res, err := h.CompareCharitableGiving(ctx, planning.CharitableGivingComparisonRequest{
		FirstCalendarYear:             2026,
		Years:                         1,
		FilingStatus:                  "single",
		TaxpayerBirthDates:            []string{"1980-01-01"},
		AnnualGiving:                  planning.USDFromCents(10000_00),
		OrdinaryIncome:                planning.USDFromCents(200000_00),
		MedicareEnrollees:             &zero,
		AsOf:                          "2026-06-15",
		IncludeHouseholdBrokerageLots: &includeLots,
	})
	if err != nil {
		t.Fatalf("CompareCharitableGiving(mixed): %v", err)
	}
	assertHouseholdCharitableIdentities(t, res)

	if res.HouseholdValuation == nil || res.HouseholdValuation.ValuationStatus != "incomplete" {
		t.Fatalf("HouseholdValuation = %+v, want incomplete", res.HouseholdValuation)
	}
	if _, known := res.HouseholdValuation.EligibleAppreciatedFMV.Value(); known {
		t.Fatalf("EligibleAppreciatedFMV.Known = true, want false when any open lot lacks a same-day quote")
	}
	if _, ok := findCharitableDiagnostic(res.HouseholdValuation.Diagnostics, "quote", "missing_quote", "brok-mixed", "lot-qqq"); !ok {
		t.Fatalf("expected missing_quote diagnostic for lot-qqq; got %+v", res.HouseholdValuation.Diagnostics)
	}
	lotsStrat := findCharitableStrategyResult(t, res, planning.CharitableStrategyAppreciatedLots)
	if !lotsStrat.Eligible || len(lotsStrat.Years[0].SelectedLots) != 1 || lotsStrat.Years[0].SelectedLots[0].LotID != "lot-vti" {
		t.Fatalf("expected only quoted lot-vti to be selected without fabricating quote for lot-qqq; got %+v", lotsStrat.Years)
	}
}
