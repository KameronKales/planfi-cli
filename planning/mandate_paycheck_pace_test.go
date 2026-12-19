package planning_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func basePaycheckCaseARequest() planning.PaycheckPaceRequest {
	// Case A: Single age 38, 10 remaining pay periods, $2,620.00 projected balance due,
	// 401(k) with employer match, and self-only HSA (10 eligible months).
	return planning.PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "single",
		Earners: []planning.PaycheckEarnerInput{
			{
				ID:                                   "primary",
				Age:                                  38,
				RemainingPayPeriods:                  10,
				GrossPerPaycheck:                     planning.USDFromCents(5000_00),
				YTDGross:                             planning.USDFromCents(75000_00),
				YTDFederalWithholding:                planning.USDFromCents(6000_00),
				CurrentFederalWithholdingPerPaycheck: planning.USDFromCents(400_00),
				K401: &planning.Paycheck401kInput{
					YTDPreTaxDeferral:        planning.USDFromCents(18500_00),
					CurrentPreTaxPerPaycheck: planning.USDFromCents(1500_00),
					EmployerMatch: &planning.Paycheck401kMatchInput{
						Tiers:     []planning.Paycheck401kMatchTier{{MatchRateBps: 10000, UpToGrossPctBps: 400}},
						HasTrueUp: false,
					},
				},
				HSA: &planning.PaycheckHSAInput{
					Coverage:                   planning.PaycheckHSACoverageSelfOnly,
					EligibleMonths:             10,
					YTDEmployee:                planning.USDFromCents(2000_00),
					YTDEmployer:                planning.USDFromCents(500_00),
					CurrentEmployeePerPaycheck: planning.USDFromCents(100_00),
				},
			},
		},
		PriorYear: &planning.PaycheckPriorYearInput{
			ReturnFiled: true,
			TotalTax:    planning.USDFromCents(11500_00),
			AGI:         planning.USDFromCents(110000_00),
		},
	}
}

func paycheckMandatePayload(alertMatCents int64, taxPriorityOrder []string) planning.HouseholdMandate {
	return planning.HouseholdMandate{
		CashReserveFloor:    planning.USDFromCents(25_000_00),
		CashReserveTarget:   planning.USDFromCents(35_000_00),
		MonthlyInvestTarget: planning.USDFromCents(2_500_00),
		AllocationTargets: []planning.MandateAllocationTarget{
			{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
			{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
		},
		MaxSingleStockBps:           1000,
		MinUmbrellaCoverageRatioBps: 10000,
		TaxPriorityOrder:            taxPriorityOrder,
		AlertMaterialityUSD:         planning.USDFromCents(alertMatCents),
		FamilyPriorities:            []string{"Max tax-advantaged payroll accounts before brokerage"},
	}
}

func mustMarshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return raw
}

func TestMandatePaycheckPaceThreeModesAndIRSZeroRegression(t *testing.T) {
	ctx := context.Background()
	req := basePaycheckCaseARequest()

	statelessRes, err := planning.CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("stateless CheckPaycheckPace: %v", err)
	}
	if statelessRes.MandateGuidance != nil || statelessRes.MandateApplied != nil {
		t.Fatalf("expected nil MandateGuidance/MandateApplied on stateless baseline, got guidance=%+v applied=%+v", statelessRes.MandateGuidance, statelessRes.MandateApplied)
	}
	statelessBytes := mustMarshalJSON(t, statelessRes)

	// Verify exact-cent IRS baseline ($2,620.00 balance due).
	if statelessRes.FederalTax == nil || statelessRes.FederalTax.ProjectedBalanceDue != planning.USDFromCents(2620_00) {
		t.Fatalf("unexpected Case A projectedBalanceDue: %+v", statelessRes.FederalTax)
	}

	// Mode 1: Household without saved mandate -> 0-byte / 0-cent diff vs stateless.
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer h.Close()

	noMandateRes, err := h.CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(no mandate): %v", err)
	}
	if !bytes.Equal(statelessBytes, mustMarshalJSON(t, noMandateRes)) {
		t.Fatalf("Mode 1 mismatch vs stateless baseline:\nwant: %s\ngot : %s", statelessBytes, mustMarshalJSON(t, noMandateRes))
	}

	// Mode 2a: Save active HouseholdMandate rev 1 ($500.00 materiality, HSA before 401k_match before 401k_max).
	rev1, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-01",
		Payload: paycheckMandatePayload(500_00, []string{
			planning.TaxPriorityEmergencyCash,
			planning.TaxPriorityHSA,
			planning.TaxPriority401kMatch,
			planning.TaxPriorityRothIRA,
			planning.TaxPriority401kMax,
			planning.TaxPriorityTaxableBrokerage,
		}),
	})
	if err != nil {
		t.Fatalf("SaveHouseholdMandate(rev1): %v", err)
	}

	hydratedRes, err := h.CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(rev1): %v", err)
	}
	if hydratedRes.MandateApplied == nil {
		t.Fatal("Mode 2a: expected MandateApplied, got nil")
	}
	if hydratedRes.MandateApplied.Revision != rev1.Revision ||
		hydratedRes.MandateApplied.EffectiveAt != "2026-06-01" ||
		!slices.Equal(hydratedRes.MandateApplied.HydratedFields, []string{"alertMaterialityUsd", "taxPriorityOrder"}) {
		t.Fatalf("Mode 2a: unexpected MandateApplied: %+v", hydratedRes.MandateApplied)
	}
	if hydratedRes.MandateGuidance == nil {
		t.Fatal("Mode 2a: expected MandateGuidance, got nil")
	}
	if hydratedRes.MandateGuidance.AlertMaterialityUSD == nil ||
		*hydratedRes.MandateGuidance.AlertMaterialityUSD != planning.USDFromCents(500_00) {
		t.Fatalf("Mode 2a: AlertMaterialityUSD = %v, want $500.00", hydratedRes.MandateGuidance.AlertMaterialityUSD)
	}
	if !hydratedRes.MandateGuidance.WithholdingDriftMaterial {
		t.Fatal("Mode 2a: expected WithholdingDriftMaterial=true ($2,620.00 >= $500.00)")
	}
	wantBucketsRev1 := []string{planning.TaxPriorityHSA, planning.TaxPriority401kMatch, planning.TaxPriority401kMax}
	if !slices.Equal(hydratedRes.MandateGuidance.PrioritizedPayrollBuckets, wantBucketsRev1) {
		t.Fatalf("Mode 2a: PrioritizedPayrollBuckets = %v, want %v", hydratedRes.MandateGuidance.PrioritizedPayrollBuckets, wantBucketsRev1)
	}

	// Verify 0-cent IRS regression: stripping MandateGuidance and MandateApplied must equal stateless bytes.
	stripped := hydratedRes
	stripped.MandateGuidance = nil
	stripped.MandateApplied = nil
	if !bytes.Equal(statelessBytes, mustMarshalJSON(t, stripped)) {
		t.Fatalf("Mode 2a mutated statutory paycheck pace fields:\nwant: %s\ngot : %s", statelessBytes, mustMarshalJSON(t, stripped))
	}

	// Mode 2b: Update mandate to rev 2 ($3,000.00 materiality > $2,620.00 drift; reordered payroll buckets).
	rev2, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt:      "2026-07-01",
		ExpectedRevision: rev1.Revision,
		Payload: paycheckMandatePayload(3000_00, []string{
			planning.TaxPriority401kMatch,
			planning.TaxPriority401kMax,
			planning.TaxPriorityHSA,
		}),
	})
	if err != nil {
		t.Fatalf("SaveHouseholdMandate(rev2): %v", err)
	}

	hydratedRev2, err := h.CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(rev2): %v", err)
	}
	if hydratedRev2.MandateApplied == nil || hydratedRev2.MandateApplied.Revision != rev2.Revision || hydratedRev2.MandateApplied.EffectiveAt != "2026-07-01" {
		t.Fatalf("Mode 2b: unexpected MandateApplied: %+v", hydratedRev2.MandateApplied)
	}
	if hydratedRev2.MandateGuidance == nil || hydratedRev2.MandateGuidance.WithholdingDriftMaterial {
		t.Fatalf("Mode 2b: expected WithholdingDriftMaterial=false ($2,620.00 < $3,000.00), got %+v", hydratedRev2.MandateGuidance)
	}
	wantBucketsRev2 := []string{planning.TaxPriority401kMatch, planning.TaxPriority401kMax, planning.TaxPriorityHSA}
	if !slices.Equal(hydratedRev2.MandateGuidance.PrioritizedPayrollBuckets, wantBucketsRev2) {
		t.Fatalf("Mode 2b: PrioritizedPayrollBuckets = %v, want %v", hydratedRev2.MandateGuidance.PrioritizedPayrollBuckets, wantBucketsRev2)
	}

	// Mode 3a: Explicit full override (including $0.00 alertMaterialityUsd) wins 100% with zero mandate leakage.
	zeroUSD := planning.USDFromCents(0)
	fullOverrideReq := req
	fullOverrideReq.AlertMaterialityUSD = &zeroUSD
	fullOverrideReq.TaxPriorityOrder = []string{planning.TaxPriority401kMax, planning.TaxPriorityHSA}
	fullOverrideRes, err := h.CheckPaycheckPace(ctx, fullOverrideReq)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(full override): %v", err)
	}
	if fullOverrideRes.MandateApplied != nil {
		t.Fatalf("Mode 3a: expected MandateApplied=nil on full explicit override, got %+v", fullOverrideRes.MandateApplied)
	}
	if fullOverrideRes.MandateGuidance == nil ||
		fullOverrideRes.MandateGuidance.AlertMaterialityUSD == nil ||
		*fullOverrideRes.MandateGuidance.AlertMaterialityUSD != zeroUSD ||
		!fullOverrideRes.MandateGuidance.WithholdingDriftMaterial ||
		!slices.Equal(fullOverrideRes.MandateGuidance.PrioritizedPayrollBuckets, []string{planning.TaxPriority401kMax, planning.TaxPriorityHSA}) {
		t.Fatalf("Mode 3a: unexpected MandateGuidance: %+v", fullOverrideRes.MandateGuidance)
	}

	// Mode 3b: Partial override — explicit $0.00 alertMaterialityUsd, omitted taxPriorityOrder.
	partialMatReq := req
	partialMatReq.AlertMaterialityUSD = &zeroUSD
	partialMatRes, err := h.CheckPaycheckPace(ctx, partialMatReq)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(partial materiality override): %v", err)
	}
	if partialMatRes.MandateApplied == nil ||
		partialMatRes.MandateApplied.Revision != rev2.Revision ||
		!slices.Equal(partialMatRes.MandateApplied.HydratedFields, []string{"taxPriorityOrder"}) {
		t.Fatalf("Mode 3b: unexpected MandateApplied: %+v", partialMatRes.MandateApplied)
	}
	if partialMatRes.MandateGuidance == nil ||
		partialMatRes.MandateGuidance.AlertMaterialityUSD == nil ||
		*partialMatRes.MandateGuidance.AlertMaterialityUSD != zeroUSD ||
		!partialMatRes.MandateGuidance.WithholdingDriftMaterial ||
		!slices.Equal(partialMatRes.MandateGuidance.PrioritizedPayrollBuckets, wantBucketsRev2) {
		t.Fatalf("Mode 3b: unexpected MandateGuidance: %+v", partialMatRes.MandateGuidance)
	}

	// Mode 3c: Partial override — explicit taxPriorityOrder, omitted alertMaterialityUsd.
	partialOrderReq := req
	partialOrderReq.TaxPriorityOrder = []string{planning.TaxPriorityHSA}
	partialOrderRes, err := h.CheckPaycheckPace(ctx, partialOrderReq)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(partial taxPriorityOrder override): %v", err)
	}
	if partialOrderRes.MandateApplied == nil ||
		partialOrderRes.MandateApplied.Revision != rev2.Revision ||
		!slices.Equal(partialOrderRes.MandateApplied.HydratedFields, []string{"alertMaterialityUsd"}) {
		t.Fatalf("Mode 3c: unexpected MandateApplied: %+v", partialOrderRes.MandateApplied)
	}
	if partialOrderRes.MandateGuidance == nil ||
		partialOrderRes.MandateGuidance.AlertMaterialityUSD == nil ||
		*partialOrderRes.MandateGuidance.AlertMaterialityUSD != planning.USDFromCents(3000_00) ||
		partialOrderRes.MandateGuidance.WithholdingDriftMaterial ||
		!slices.Equal(partialOrderRes.MandateGuidance.PrioritizedPayrollBuckets, []string{planning.TaxPriorityHSA}) {
		t.Fatalf("Mode 3c: unexpected MandateGuidance: %+v", partialOrderRes.MandateGuidance)
	}

	// Archived mandate behaves identically to Mode 1 (0-byte diff vs stateless).
	if _, err := h.ArchiveHouseholdMandate(ctx, planning.ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-08-01",
		ExpectedRevision: rev2.Revision,
	}); err != nil {
		t.Fatalf("ArchiveHouseholdMandate: %v", err)
	}
	afterArchiveRes, err := h.CheckPaycheckPace(ctx, req)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(after archive): %v", err)
	}
	if !bytes.Equal(statelessBytes, mustMarshalJSON(t, afterArchiveRes)) {
		t.Fatalf("archived mandate did not return to stateless baseline:\nwant: %s\ngot : %s", statelessBytes, mustMarshalJSON(t, afterArchiveRes))
	}
}

func TestMandatePaycheckPaceMaterialityAndPayrollBucketBoundaries(t *testing.T) {
	ctx := context.Background()

	// 1. Exact inclusive boundary on underwithholding ($2,620.00 balance due).
	reqExact := basePaycheckCaseARequest()
	exactMat := planning.USDFromCents(2620_00)
	reqExact.AlertMaterialityUSD = &exactMat
	resExact, err := planning.CheckPaycheckPace(ctx, reqExact)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(exact boundary): %v", err)
	}
	if resExact.MandateGuidance == nil || !resExact.MandateGuidance.WithholdingDriftMaterial {
		t.Fatalf("expected WithholdingDriftMaterial=true at exact $2,620.00 == $2,620.00 boundary, got %+v", resExact.MandateGuidance)
	}
	if resExact.MandateGuidance.PrioritizedPayrollBuckets == nil || len(resExact.MandateGuidance.PrioritizedPayrollBuckets) != 0 {
		t.Fatalf("expected non-nil empty PrioritizedPayrollBuckets when taxPriorityOrder omitted, got %#v", resExact.MandateGuidance.PrioritizedPayrollBuckets)
	}

	overMat := planning.USDFromCents(2620_01)
	reqAbove := basePaycheckCaseARequest()
	reqAbove.AlertMaterialityUSD = &overMat
	resAbove, err := planning.CheckPaycheckPace(ctx, reqAbove)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(1 cent above boundary): %v", err)
	}
	if resAbove.MandateGuidance == nil || resAbove.MandateGuidance.WithholdingDriftMaterial {
		t.Fatalf("expected WithholdingDriftMaterial=false at $2,620.00 < $2,620.01, got %+v", resAbove.MandateGuidance)
	}

	// 2. Overwithholding (negative projectedBalanceDue): -$500.00 drift.
	// Case A total federal tax is $12,620.00; set ytdWH=$9,120.00 + 10*$400.00 = $13,120.00 -> balanceDue = -$500.00.
	overWHReq := basePaycheckCaseARequest()
	overWHReq.Earners[0].YTDFederalWithholding = planning.USDFromCents(9120_00)
	mat500 := planning.USDFromCents(500_00)
	overWHReq.AlertMaterialityUSD = &mat500
	overWHRes, err := planning.CheckPaycheckPace(ctx, overWHReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(overwithholding): %v", err)
	}
	if overWHRes.FederalTax.ProjectedBalanceDue != planning.USDFromCents(-500_00) ||
		overWHRes.FederalTax.ProjectedOverwithholding != planning.USDFromCents(500_00) {
		t.Fatalf("unexpected overwithholding setup: balanceDue=%s overwithholding=%s", overWHRes.FederalTax.ProjectedBalanceDue, overWHRes.FederalTax.ProjectedOverwithholding)
	}
	if overWHRes.MandateGuidance == nil || !overWHRes.MandateGuidance.WithholdingDriftMaterial {
		t.Fatalf("expected WithholdingDriftMaterial=true on -$500.00 overwithholding vs $500.00 threshold, got %+v", overWHRes.MandateGuidance)
	}

	mat50001 := planning.USDFromCents(500_01)
	overWHReq.AlertMaterialityUSD = &mat50001
	overWHBelow, err := planning.CheckPaycheckPace(ctx, overWHReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(overwithholding below threshold): %v", err)
	}
	if overWHBelow.MandateGuidance == nil || overWHBelow.MandateGuidance.WithholdingDriftMaterial {
		t.Fatalf("expected WithholdingDriftMaterial=false on -$500.00 vs $500.01 threshold, got %+v", overWHBelow.MandateGuidance)
	}

	// 3. Exact $0.00 withholding drift: WithholdingDriftMaterial must be false even with $0.00 threshold or omitted threshold.
	zeroDriftReq := basePaycheckCaseARequest()
	zeroDriftReq.Earners[0].YTDFederalWithholding = planning.USDFromCents(8620_00) // $8,620 + $4,000 = $12,620 == exact tax
	zeroMat := planning.USDFromCents(0)
	zeroDriftReq.AlertMaterialityUSD = &zeroMat
	zeroDriftRes, err := planning.CheckPaycheckPace(ctx, zeroDriftReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(zero drift): %v", err)
	}
	if zeroDriftRes.FederalTax.ProjectedBalanceDue != planning.USDFromCents(0) {
		t.Fatalf("expected $0.00 balanceDue, got %s", zeroDriftRes.FederalTax.ProjectedBalanceDue)
	}
	if zeroDriftRes.MandateGuidance == nil || zeroDriftRes.MandateGuidance.WithholdingDriftMaterial {
		t.Fatalf("expected WithholdingDriftMaterial=false when drift is $0.00, got %+v", zeroDriftRes.MandateGuidance)
	}

	// 4. TaxPriorityOrder-only (no alertMaterialityUsd): nonzero drift is material, zero drift is not, alertMaterialityUsd omitted.
	orderOnlyNonZero := basePaycheckCaseARequest()
	orderOnlyNonZero.TaxPriorityOrder = []string{planning.TaxPriority401kMax, planning.TaxPriority401kMatch, planning.TaxPriorityHSA}
	resOrderOnly, err := planning.CheckPaycheckPace(ctx, orderOnlyNonZero)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(order only): %v", err)
	}
	if resOrderOnly.MandateGuidance == nil ||
		resOrderOnly.MandateGuidance.AlertMaterialityUSD != nil ||
		!resOrderOnly.MandateGuidance.WithholdingDriftMaterial ||
		!slices.Equal(resOrderOnly.MandateGuidance.PrioritizedPayrollBuckets, []string{planning.TaxPriority401kMax, planning.TaxPriority401kMatch, planning.TaxPriorityHSA}) {
		t.Fatalf("unexpected order-only guidance: %+v", resOrderOnly.MandateGuidance)
	}
	zeroDriftOrderOnly := zeroDriftReq
	zeroDriftOrderOnly.AlertMaterialityUSD = nil
	zeroDriftOrderOnly.TaxPriorityOrder = []string{planning.TaxPriorityHSA}
	resZeroOrderOnly, err := planning.CheckPaycheckPace(ctx, zeroDriftOrderOnly)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(zero drift order only): %v", err)
	}
	if resZeroOrderOnly.MandateGuidance == nil || resZeroOrderOnly.MandateGuidance.AlertMaterialityUSD != nil || resZeroOrderOnly.MandateGuidance.WithholdingDriftMaterial {
		t.Fatalf("unexpected zero-drift order-only guidance: %+v", resZeroOrderOnly.MandateGuidance)
	}

	// 5. Payroll bucket applicability matrix.
	fullOrder := []string{
		planning.TaxPriorityEmergencyCash,
		planning.TaxPriority401kMatch,
		planning.TaxPriorityHSA,
		planning.TaxPriorityRothIRA,
		planning.TaxPriority401kMax,
		planning.TaxPriorityTaxableBrokerage,
	}

	// 5a: 401(k) without employerMatch + HSA -> ["hsa", "401k_max"] (401k_match omitted).
	noMatchReq := basePaycheckCaseARequest()
	noMatchReq.Earners[0].K401.EmployerMatch = nil
	noMatchReq.TaxPriorityOrder = fullOrder
	noMatchRes, err := planning.CheckPaycheckPace(ctx, noMatchReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(no match): %v", err)
	}
	if !slices.Equal(noMatchRes.MandateGuidance.PrioritizedPayrollBuckets, []string{planning.TaxPriorityHSA, planning.TaxPriority401kMax}) {
		t.Fatalf("no-match buckets = %v, want [hsa 401k_max]", noMatchRes.MandateGuidance.PrioritizedPayrollBuckets)
	}

	// 5b: 401(k) with match, no HSA -> ["401k_match", "401k_max"].
	noHSAReq := basePaycheckCaseARequest()
	noHSAReq.Earners[0].HSA = nil
	noHSAReq.TaxPriorityOrder = fullOrder
	noHSARes, err := planning.CheckPaycheckPace(ctx, noHSAReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(no HSA): %v", err)
	}
	if !slices.Equal(noHSARes.MandateGuidance.PrioritizedPayrollBuckets, []string{planning.TaxPriority401kMatch, planning.TaxPriority401kMax}) {
		t.Fatalf("no-HSA buckets = %v, want [401k_match 401k_max]", noHSARes.MandateGuidance.PrioritizedPayrollBuckets)
	}

	// 5c: HSA with 0 eligible months (ineligible, $0 limit) -> hsa excluded.
	zeroMonthHSAReq := basePaycheckCaseARequest()
	zeroMonthHSAReq.Earners[0].K401 = nil
	zeroMonthHSAReq.Earners[0].HSA.EligibleMonths = 0
	zeroMonthHSAReq.TaxPriorityOrder = fullOrder
	zeroMonthHSARes, err := planning.CheckPaycheckPace(ctx, zeroMonthHSAReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(0-month HSA): %v", err)
	}
	if len(zeroMonthHSARes.MandateGuidance.PrioritizedPayrollBuckets) != 0 {
		t.Fatalf("0-month HSA buckets = %v, want []", zeroMonthHSARes.MandateGuidance.PrioritizedPayrollBuckets)
	}

	// 5d: No 401(k), no HSA -> non-nil empty slice [].
	neitherReq := basePaycheckCaseARequest()
	neitherReq.Earners[0].K401 = nil
	neitherReq.Earners[0].HSA = nil
	neitherReq.TaxPriorityOrder = fullOrder
	neitherRes, err := planning.CheckPaycheckPace(ctx, neitherReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(neither): %v", err)
	}
	if neitherRes.MandateGuidance == nil || neitherRes.MandateGuidance.PrioritizedPayrollBuckets == nil || len(neitherRes.MandateGuidance.PrioritizedPayrollBuckets) != 0 {
		t.Fatalf("neither buckets = %#v, want []string{}", neitherRes.MandateGuidance)
	}

	// 5e: Multi-earner MFJ splits 401(k)+match on earner 0 and HSA on earner 1 -> all 3 buckets in exact order.
	mfjReq := planning.PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "married_joint",
		Earners: []planning.PaycheckEarnerInput{
			{
				ID:                                   "spouse-a",
				Age:                                  40,
				RemainingPayPeriods:                  10,
				GrossPerPaycheck:                     planning.USDFromCents(6000_00),
				YTDGross:                             planning.USDFromCents(90000_00),
				YTDFederalWithholding:                planning.USDFromCents(12000_00),
				CurrentFederalWithholdingPerPaycheck: planning.USDFromCents(800_00),
				K401: &planning.Paycheck401kInput{
					YTDPreTaxDeferral:        planning.USDFromCents(10000_00),
					CurrentPreTaxPerPaycheck: planning.USDFromCents(1000_00),
					EmployerMatch: &planning.Paycheck401kMatchInput{
						Tiers: []planning.Paycheck401kMatchTier{{MatchRateBps: 10000, UpToGrossPctBps: 400}},
					},
				},
			},
			{
				ID:                                   "spouse-b",
				Age:                                  39,
				RemainingPayPeriods:                  10,
				GrossPerPaycheck:                     planning.USDFromCents(5000_00),
				YTDGross:                             planning.USDFromCents(75000_00),
				YTDFederalWithholding:                planning.USDFromCents(9000_00),
				CurrentFederalWithholdingPerPaycheck: planning.USDFromCents(600_00),
				HSA: &planning.PaycheckHSAInput{
					Coverage:                   planning.PaycheckHSACoverageFamily,
					EligibleMonths:             12,
					YTDEmployee:                planning.USDFromCents(4000_00),
					CurrentEmployeePerPaycheck: planning.USDFromCents(300_00),
				},
			},
		},
		TaxPriorityOrder: []string{planning.TaxPriorityHSA, planning.TaxPriority401kMax, planning.TaxPriority401kMatch},
	}
	mfjRes, err := planning.CheckPaycheckPace(ctx, mfjReq)
	if err != nil {
		t.Fatalf("CheckPaycheckPace(MFJ split benefits): %v", err)
	}
	if !slices.Equal(mfjRes.MandateGuidance.PrioritizedPayrollBuckets, []string{planning.TaxPriorityHSA, planning.TaxPriority401kMax, planning.TaxPriority401kMatch}) {
		t.Fatalf("MFJ buckets = %v, want [hsa 401k_max 401k_match]", mfjRes.MandateGuidance.PrioritizedPayrollBuckets)
	}
}

func TestMandatePaycheckPaceValidationUnsupportedReadOnlyAndRace(t *testing.T) {
	ctx := context.Background()

	// 1. Go validation errors with exact RFC 6901 JSON pointers.
	negUSD := planning.USDFromCents(-1)
	overMaxUSD := planning.USDFromCents(planning.HouseholdMandateMaxUSDCents + 1)

	validationCases := []struct {
		name        string
		mutate      func(*planning.PaycheckPaceRequest)
		wantPointer string
	}{
		{
			name:        "negative alertMaterialityUsd",
			mutate:      func(r *planning.PaycheckPaceRequest) { r.AlertMaterialityUSD = &negUSD },
			wantPointer: "/alertMaterialityUsd",
		},
		{
			name:        "alertMaterialityUsd above $1B",
			mutate:      func(r *planning.PaycheckPaceRequest) { r.AlertMaterialityUSD = &overMaxUSD },
			wantPointer: "/alertMaterialityUsd",
		},
		{
			name:        "explicit empty taxPriorityOrder",
			mutate:      func(r *planning.PaycheckPaceRequest) { r.TaxPriorityOrder = []string{} },
			wantPointer: "/taxPriorityOrder",
		},
		{
			name: "unknown taxPriorityOrder token",
			mutate: func(r *planning.PaycheckPaceRequest) {
				r.TaxPriorityOrder = []string{planning.TaxPriorityHSA, "crypto"}
			},
			wantPointer: "/taxPriorityOrder/1",
		},
		{
			name: "duplicate taxPriorityOrder token",
			mutate: func(r *planning.PaycheckPaceRequest) {
				r.TaxPriorityOrder = []string{planning.TaxPriorityHSA, planning.TaxPriorityHSA}
			},
			wantPointer: "/taxPriorityOrder/1",
		},
		{
			name: "more than 8 taxPriorityOrder tokens",
			mutate: func(r *planning.PaycheckPaceRequest) {
				r.TaxPriorityOrder = []string{
					planning.TaxPriorityEmergencyCash,
					planning.TaxPriorityHighInterestDebt,
					planning.TaxPriority401kMatch,
					planning.TaxPriorityHSA,
					planning.TaxPriorityRothIRA,
					planning.TaxPriority401kMax,
					planning.TaxPriority529,
					planning.TaxPriorityTaxableBrokerage,
					planning.TaxPriorityHSA,
				}
			},
			wantPointer: "/taxPriorityOrder",
		},
	}

	hMem, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	defer hMem.Close()
	if _, err := hMem.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-01",
		Payload:     paycheckMandatePayload(500_00, []string{planning.TaxPriority401kMatch, planning.TaxPriorityHSA}),
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}

	for _, tc := range validationCases {
		t.Run(tc.name, func(t *testing.T) {
			req := basePaycheckCaseARequest()
			tc.mutate(&req)
			for _, label := range []string{"stateless", "household"} {
				var err error
				if label == "stateless" {
					_, err = planning.CheckPaycheckPace(ctx, req)
				} else {
					_, err = hMem.CheckPaycheckPace(ctx, req)
				}
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("%s: expected ErrInvalidInput, got %v", label, err)
				}
				if ptr, ok := contractjson.Pointer(err); !ok || ptr != tc.wantPointer {
					t.Fatalf("%s: pointer = (%q, %v), want %q (err=%v)", label, ptr, ok, tc.wantPointer, err)
				}
			}
		})
	}

	// 2. Strict JSON decoding rejects null alertMaterialityUsd / taxPriorityOrder / null array element.
	jsonRejectCases := []struct {
		name        string
		raw         string
		wantPointer string
	}{
		{
			name:        "null alertMaterialityUsd",
			raw:         `{"filingStatus":"single","earners":[{"id":"p","age":38,"remainingPayPeriods":1,"grossPerPaycheck":{"currency":"USD","amount":"1000.00"},"ytdGross":{"currency":"USD","amount":"1000.00"},"ytdFederalWithholding":{"currency":"USD","amount":"100.00"},"currentFederalWithholdingPerPaycheck":{"currency":"USD","amount":"100.00"}}],"alertMaterialityUsd":null}`,
			wantPointer: "/alertMaterialityUsd",
		},
		{
			name:        "null taxPriorityOrder",
			raw:         `{"filingStatus":"single","earners":[{"id":"p","age":38,"remainingPayPeriods":1,"grossPerPaycheck":{"currency":"USD","amount":"1000.00"},"ytdGross":{"currency":"USD","amount":"1000.00"},"ytdFederalWithholding":{"currency":"USD","amount":"100.00"},"currentFederalWithholdingPerPaycheck":{"currency":"USD","amount":"100.00"}}],"taxPriorityOrder":null}`,
			wantPointer: "/taxPriorityOrder",
		},
		{
			name:        "null element in taxPriorityOrder",
			raw:         `{"filingStatus":"single","earners":[{"id":"p","age":38,"remainingPayPeriods":1,"grossPerPaycheck":{"currency":"USD","amount":"1000.00"},"ytdGross":{"currency":"USD","amount":"1000.00"},"ytdFederalWithholding":{"currency":"USD","amount":"100.00"},"currentFederalWithholdingPerPaycheck":{"currency":"USD","amount":"100.00"}}],"taxPriorityOrder":["hsa",null]}`,
			wantPointer: "/taxPriorityOrder/1",
		},
	}
	for _, tc := range jsonRejectCases {
		t.Run(tc.name, func(t *testing.T) {
			var decoded planning.PaycheckPaceRequest
			err := json.Unmarshal([]byte(tc.raw), &decoded)
			if err == nil {
				t.Fatalf("expected UnmarshalJSON error for %s", tc.name)
			}
			if ptr, ok := contractjson.Pointer(err); !ok || ptr != tc.wantPointer {
				t.Fatalf("pointer = (%q, %v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
			}
		})
	}

	// 3. Unsupported requiredTaxTreatments fails closed with nil MandateGuidance and nil MandateApplied.
	unsupReq := basePaycheckCaseARequest()
	unsupReq.RequiredTaxTreatments = []string{planning.PaycheckTreatmentStateTax}
	unsupRes, err := hMem.CheckPaycheckPace(ctx, unsupReq)
	if err != nil {
		t.Fatalf("h.CheckPaycheckPace(unsupported): %v", err)
	}
	if unsupRes.Status != planning.PaycheckPaceStatusUnsupported || unsupRes.MandateGuidance != nil || unsupRes.MandateApplied != nil {
		t.Fatalf("expected fail-closed unsupported with nil guidance/applied, got %+v", unsupRes)
	}

	// 4. SQLite OpenReadOnly does not mutate DB bytes and creates zero sidecar files.
	t.Run("sqlite_readonly_and_race", func(t *testing.T) {
		requireSQLite(t)
		dbPath := filepath.Join(t.TempDir(), "mandate-paycheck.sqlite")
		hRW, err := planning.Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if _, err := hRW.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
			EffectiveAt: "2026-06-01",
			Payload:     paycheckMandatePayload(500_00, []string{planning.TaxPriorityHSA, planning.TaxPriority401kMatch}),
		}); err != nil {
			hRW.Close()
			t.Fatalf("SaveHouseholdMandate(sqlite): %v", err)
		}
		if err := hRW.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		beforeBytes, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatalf("ReadFile before: %v", err)
		}
		beforeSum := sha256.Sum256(beforeBytes)

		hRO, err := planning.OpenReadOnly(ctx, dbPath)
		if err != nil {
			t.Fatalf("OpenReadOnly: %v", err)
		}
		defer hRO.Close()

		// Exercise concurrent -race reads against the read-only SQLite household.
		var wg sync.WaitGroup
		errCh := make(chan error, 8)
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, callErr := hRO.CheckPaycheckPace(ctx, basePaycheckCaseARequest())
				if callErr != nil {
					errCh <- callErr
					return
				}
				if res.MandateApplied == nil || res.MandateGuidance == nil || !res.MandateGuidance.WithholdingDriftMaterial {
					errCh <- errors.New("missing expected hydrated mandate guidance")
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for callErr := range errCh {
			t.Fatalf("concurrent read-only CheckPaycheckPace failed: %v", callErr)
		}

		afterBytes, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatalf("ReadFile after: %v", err)
		}
		if sha256.Sum256(afterBytes) != beforeSum {
			t.Fatal("OpenReadOnly CheckPaycheckPace mutated SQLite file bytes")
		}
		for _, suffix := range []string{"-wal", "-shm"} {
			if _, statErr := os.Stat(dbPath + suffix); !os.IsNotExist(statErr) {
				t.Fatalf("unexpected sidecar %s created during read-only CheckPaycheckPace", dbPath+suffix)
			}
		}
	})

	// 5. Future schemaVersion > 1 fails closed with ErrUnsupportedSchemaVersion.
	futureStore := memory.New()
	if err := futureStore.Update(ctx, func(tx household.Writer) error {
		envJSON := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T00:00:00Z","payload":{}}`
		rec, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: envJSON})
		if err != nil {
			return err
		}
		return tx.Put(storage.K("householdmandate", planning.HouseholdMandateDefaultID), rec)
	}); err != nil {
		t.Fatalf("seed future mandate: %v", err)
	}
	hFuture, err := planning.WithStore(futureStore)
	if err != nil {
		t.Fatalf("WithStore(future): %v", err)
	}
	defer hFuture.Close()
	if _, err := hFuture.CheckPaycheckPace(ctx, basePaycheckCaseARequest()); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("expected ErrUnsupportedSchemaVersion on future mandate schemaVersion=2, got %v", err)
	}
}
