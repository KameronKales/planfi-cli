package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/planning"
)

func assertCarryforwardReconciliation(t *testing.T, res planning.CapitalLossCarryforwardResult) {
	t.Helper()
	if res.Totals == nil {
		t.Fatalf("expected non-nil totals for complete result")
	}
	for _, row := range res.Rows {
		if row.ReconciliationDelta.Cents() != 0 {
			t.Fatalf("year %d reconciliationDelta = %s, want $0.00", row.TaxYear, row.ReconciliationDelta)
		}
		lhs := row.OpeningTotalLoss.Cents() + row.NewTotalLosses.Cents()
		rhs := row.GainsOffset.Cents() + row.OrdinaryOffset.Cents() + row.EndingTotalLoss.Cents()
		if lhs != rhs {
			t.Fatalf("year %d total conservation failed: opening(%d)+new(%d)=%d != gains(%d)+ord(%d)+ending(%d)=%d",
				row.TaxYear, row.OpeningTotalLoss.Cents(), row.NewTotalLosses.Cents(), lhs,
				row.GainsOffset.Cents(), row.OrdinaryOffset.Cents(), row.EndingTotalLoss.Cents(), rhs)
		}
		stLHS := row.OpeningShortTermLoss.Cents() + row.NewShortTermLosses.Cents()
		stRHS := row.ShortTermLossAppliedToGain.Cents() + row.ShortTermOrdinaryOffset.Cents() + row.EndingShortTermLoss.Cents()
		if stLHS != stRHS {
			t.Fatalf("year %d ST conservation failed: %d != %d", row.TaxYear, stLHS, stRHS)
		}
		ltLHS := row.OpeningLongTermLoss.Cents() + row.NewLongTermLosses.Cents()
		ltRHS := row.LongTermLossAppliedToGain.Cents() + row.LongTermOrdinaryOffset.Cents() + row.EndingLongTermLoss.Cents()
		if ltLHS != ltRHS {
			t.Fatalf("year %d LT conservation failed: %d != %d", row.TaxYear, ltLHS, ltRHS)
		}
		if row.ShortTermLossAppliedToGain.Cents()+row.LongTermLossAppliedToGain.Cents() != row.GainsOffset.Cents() {
			t.Fatalf("year %d gain loss-applied sum != gainsOffset", row.TaxYear)
		}
		if row.ShortTermGainsOffset.Cents()+row.LongTermGainsOffset.Cents() != row.GainsOffset.Cents() {
			t.Fatalf("year %d gain offset split sum != gainsOffset", row.TaxYear)
		}
		if row.ShortTermOrdinaryOffset.Cents()+row.LongTermOrdinaryOffset.Cents() != row.OrdinaryOffset.Cents() {
			t.Fatalf("year %d ordinary offset split sum != ordinaryOffset", row.TaxYear)
		}
		if row.RealizedShortTermGains.Cents()-row.ShortTermGainsOffset.Cents() != row.TaxableShortTermGain.Cents() {
			t.Fatalf("year %d taxable ST gain mismatch", row.TaxYear)
		}
		if row.RealizedLongTermGains.Cents()-row.LongTermGainsOffset.Cents() != row.TaxableLongTermGain.Cents() {
			t.Fatalf("year %d taxable LT gain mismatch", row.TaxYear)
		}
	}
	tot := res.Totals
	if tot.ReconciliationDelta.Cents() != 0 {
		t.Fatalf("totals reconciliationDelta = %s, want $0.00", tot.ReconciliationDelta)
	}
	totLHS := tot.InitialTotalLoss.Cents() + tot.TotalNewLosses.Cents()
	totRHS := tot.TotalGainsOffset.Cents() + tot.TotalOrdinaryOffset.Cents() + tot.FinalTotalLoss.Cents()
	if totLHS != totRHS {
		t.Fatalf("totals conservation failed: %d != %d", totLHS, totRHS)
	}
}

func TestProjectCapitalLossCarryforwardSTFirstAndMFJVsMFS(t *testing.T) {
	ctx := t.Context()

	// Independent derivation:
	// Opening $4,000.00 ST + $5,000.00 LT = $9,000.00 total, no future gains/losses.
	// MFJ ($3,000.00/yr cap) over 4 years (2026-2029):
	//   2026: ST ord $3,000.00, LT ord $0.00 -> end $1,000.00 ST, $5,000.00 LT
	//   2027: ST ord $1,000.00, LT ord $2,000.00 -> end $0.00 ST, $3,000.00 LT
	//   2028: ST ord $0.00, LT ord $3,000.00 -> end $0.00 ST, $0.00 LT (exhausted)
	//   2029: $0.00 across all flows
	mfj, err := planning.ProjectCapitalLossCarryforward(ctx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear:         2026,
		Years:                4,
		FilingStatus:         "married_joint",
		OpeningShortTermLoss: planning.USDFromCents(400000),
		OpeningLongTermLoss:  planning.USDFromCents(500000),
	})
	if err != nil || mfj.Status != "complete" {
		t.Fatalf("MFJ carryforward failed: %+v (%v)", mfj, err)
	}
	assertCarryforwardReconciliation(t, mfj)
	if mfj.OrdinaryLossDeductionCap.Cents() != 300000 || mfj.CapRuleBasis != specialist.TaxRuleBasisStatutoryUnindexed {
		t.Fatalf("unexpected MFJ cap/basis: %s / %q", mfj.OrdinaryLossDeductionCap, mfj.CapRuleBasis)
	}
	if len(mfj.Rows) != 4 {
		t.Fatalf("expected 4 rows, got %d", len(mfj.Rows))
	}
	// Year 1 (2026): ST-first ordinary consumption.
	if mfj.Rows[0].ShortTermOrdinaryOffset.Cents() != 300000 || mfj.Rows[0].LongTermOrdinaryOffset.Cents() != 0 ||
		mfj.Rows[0].EndingShortTermLoss.Cents() != 100000 || mfj.Rows[0].EndingLongTermLoss.Cents() != 500000 {
		t.Fatalf("unexpected MFJ year 1 row: %+v", mfj.Rows[0])
	}
	// Year 2 (2027): remaining $1,000 ST consumed before $2,000 LT.
	if mfj.Rows[1].ShortTermOrdinaryOffset.Cents() != 100000 || mfj.Rows[1].LongTermOrdinaryOffset.Cents() != 200000 ||
		mfj.Rows[1].EndingShortTermLoss.Cents() != 0 || mfj.Rows[1].EndingLongTermLoss.Cents() != 300000 {
		t.Fatalf("unexpected MFJ year 2 row: %+v", mfj.Rows[1])
	}
	// Year 3 (2028): final $3,000 LT consumed -> exhausted.
	if mfj.Rows[2].LongTermOrdinaryOffset.Cents() != 300000 || mfj.Rows[2].EndingTotalLoss.Cents() != 0 {
		t.Fatalf("unexpected MFJ year 3 row: %+v", mfj.Rows[2])
	}
	// Year 4 (2029): $0 opening, $0 offset, $0 ending.
	if mfj.Rows[3].OpeningTotalLoss.Cents() != 0 || mfj.Rows[3].OrdinaryOffset.Cents() != 0 || mfj.Rows[3].EndingTotalLoss.Cents() != 0 {
		t.Fatalf("unexpected MFJ year 4 row: %+v", mfj.Rows[3])
	}
	if !mfj.Totals.Exhausted || mfj.Totals.ExhaustedTaxYear != 2028 ||
		mfj.Totals.TotalShortTermOrdinaryOffset.Cents() != 400000 ||
		mfj.Totals.TotalLongTermOrdinaryOffset.Cents() != 500000 ||
		mfj.Totals.TotalOrdinaryOffset.Cents() != 900000 {
		t.Fatalf("unexpected MFJ totals: %+v", mfj.Totals)
	}

	// Same opening $4,000 ST + $5,000 LT under married_separate ($1,500.00/yr cap) over 6 years (2026-2031):
	//   2026: ST ord $1,500 -> end $2,500 ST, $5,000 LT
	//   2027: ST ord $1,500 -> end $1,000 ST, $5,000 LT
	//   2028: ST ord $1,000, LT ord $500 -> end $0 ST, $4,500 LT
	//   2029: LT ord $1,500 -> end $0 ST, $3,000 LT
	//   2030: LT ord $1,500 -> end $0 ST, $1,500 LT
	//   2031: LT ord $1,500 -> end $0 ST, $0 LT (exhausted 2031)
	mfs, err := planning.ProjectCapitalLossCarryforward(ctx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear:         2026,
		Years:                6,
		FilingStatus:         "married_separate",
		OpeningShortTermLoss: planning.USDFromCents(400000),
		OpeningLongTermLoss:  planning.USDFromCents(500000),
	})
	if err != nil || mfs.Status != "complete" {
		t.Fatalf("MFS carryforward failed: %+v (%v)", mfs, err)
	}
	assertCarryforwardReconciliation(t, mfs)
	if mfs.OrdinaryLossDeductionCap.Cents() != 150000 {
		t.Fatalf("expected MFS cap $1,500.00, got %s", mfs.OrdinaryLossDeductionCap)
	}
	if mfs.Rows[2].TaxYear != 2028 ||
		mfs.Rows[2].ShortTermOrdinaryOffset.Cents() != 100000 ||
		mfs.Rows[2].LongTermOrdinaryOffset.Cents() != 50000 ||
		mfs.Rows[2].EndingShortTermLoss.Cents() != 0 ||
		mfs.Rows[2].EndingLongTermLoss.Cents() != 450000 {
		t.Fatalf("unexpected MFS year 3 crossover row: %+v", mfs.Rows[2])
	}
	if !mfs.Totals.Exhausted || mfs.Totals.ExhaustedTaxYear != 2031 || mfs.Totals.FinalTotalLoss.Cents() != 0 {
		t.Fatalf("unexpected MFS totals: %+v", mfs.Totals)
	}
}

func TestProjectCapitalLossCarryforwardCrossNettingNewLossesAndNonRoundCents(t *testing.T) {
	ctx := t.Context()
	usdPtr := func(cents int64) *planning.USD { u := planning.USDFromCents(cents); return &u }

	// Opening: $8,000.37 ST, $2,000.13 LT (total $10,000.50).
	// Annual baseline: $0.00 gains/losses.
	// Year 1 (2026, single $3,000 cap): LT gain $5,000.13.
	//   - Same-character: $2,000.13 LT loss offsets $2,000.13 LT gain -> $3,000.00 rem LT gain.
	//   - Cross-character: $3,000.00 ST loss offsets $3,000.00 rem LT gain -> $5,000.37 rem ST loss.
	//   - Ordinary offset: $3,000.00 ST loss -> end $2,000.37 ST, $0.00 LT.
	// Year 2 (2027, single $3,000 cap): new LT loss $10,000.00, ST gain $6,000.37.
	//   - Same-character: $2,000.37 ST loss offsets $2,000.37 ST gain -> $4,000.00 rem ST gain.
	//   - Cross-character: $4,000.00 LT loss offsets $4,000.00 rem ST gain -> $6,000.00 rem LT loss.
	//   - Ordinary offset: $3,000.00 LT loss -> end $0.00 ST, $3,000.00 LT.
	// Year 3 (2028, override to married_separate $1,500 cap): ST gain $0, LT gain $0.
	//   - Ordinary offset: $1,500.00 LT loss -> end $0.00 ST, $1,500.00 LT (not exhausted).
	res, err := planning.ProjectCapitalLossCarryforward(ctx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear:         2026,
		Years:                3,
		FilingStatus:         "single",
		OpeningShortTermLoss: planning.USDFromCents(800037),
		OpeningLongTermLoss:  planning.USDFromCents(200013),
		YearOverrides: []planning.CapitalLossCarryforwardYearInput{
			{
				TaxYear:               2026,
				RealizedLongTermGains: usdPtr(500013),
			},
			{
				TaxYear:                2027,
				RealizedShortTermGains: usdPtr(600037),
				NewLongTermLosses:      usdPtr(1000000),
			},
			{
				TaxYear:      2028,
				FilingStatus: "married_separate",
			},
		},
	})
	if err != nil || res.Status != "complete" {
		t.Fatalf("cross-netting carryforward failed: %+v (%v)", res, err)
	}
	assertCarryforwardReconciliation(t, res)

	y1 := res.Rows[0]
	if y1.ShortTermLossAppliedToGain.Cents() != 300000 ||
		y1.LongTermLossAppliedToGain.Cents() != 200013 ||
		y1.LongTermGainsOffset.Cents() != 500013 ||
		y1.TaxableLongTermGain.Cents() != 0 ||
		y1.ShortTermOrdinaryOffset.Cents() != 300000 ||
		y1.EndingShortTermLoss.Cents() != 200037 ||
		y1.EndingLongTermLoss.Cents() != 0 {
		t.Fatalf("unexpected year 1 cross-netting row: %+v", y1)
	}

	y2 := res.Rows[1]
	if y2.ShortTermLossAppliedToGain.Cents() != 200037 ||
		y2.LongTermLossAppliedToGain.Cents() != 400000 ||
		y2.ShortTermGainsOffset.Cents() != 600037 ||
		y2.TaxableShortTermGain.Cents() != 0 ||
		y2.LongTermOrdinaryOffset.Cents() != 300000 ||
		y2.EndingShortTermLoss.Cents() != 0 ||
		y2.EndingLongTermLoss.Cents() != 300000 {
		t.Fatalf("unexpected year 2 reverse cross-netting row: %+v", y2)
	}

	y3 := res.Rows[2]
	if y3.FilingStatus != "married_separate" ||
		y3.OrdinaryLossDeductionCap.Cents() != 150000 ||
		y3.LongTermOrdinaryOffset.Cents() != 150000 ||
		y3.EndingLongTermLoss.Cents() != 150000 {
		t.Fatalf("unexpected year 3 MFS override row: %+v", y3)
	}

	if res.Totals.Exhausted || res.Totals.ExhaustedTaxYear != 0 || res.Totals.FinalTotalLoss.Cents() != 150000 {
		t.Fatalf("unexpected cross-netting totals: %+v", res.Totals)
	}
}

func TestProjectCapitalLossCarryforward40YearHorizonAndReExhaustion(t *testing.T) {
	ctx := t.Context()
	usdPtr := func(cents int64) *planning.USD { u := planning.USDFromCents(cents); return &u }

	// 40-year horizon with $120,000.00 LT loss ($3,000/yr) exhausts exactly in year 40 (2065).
	res40, err := planning.ProjectCapitalLossCarryforward(ctx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear:        2026,
		Years:               40,
		FilingStatus:        "single",
		OpeningLongTermLoss: planning.USDFromCents(12000000),
	})
	if err != nil || res40.Status != "complete" {
		t.Fatalf("40-year projection failed: %+v (%v)", res40, err)
	}
	assertCarryforwardReconciliation(t, res40)
	if len(res40.Rows) != 40 || !res40.Totals.Exhausted || res40.Totals.ExhaustedTaxYear != 2065 {
		t.Fatalf("expected exhaustion in 2065 across 40 rows, got len=%d totals=%+v", len(res40.Rows), res40.Totals)
	}

	// Re-exhaustion: $3,000 initial exhausts in 2026, then new $5,000 ST loss arrives in 2027,
	// so permanent exhaustion occurs in 2028 (not 2026).
	reExh, err := planning.ProjectCapitalLossCarryforward(ctx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear:         2026,
		Years:                4,
		FilingStatus:         "single",
		OpeningShortTermLoss: planning.USDFromCents(300000),
		YearOverrides: []planning.CapitalLossCarryforwardYearInput{
			{TaxYear: 2027, NewShortTermLosses: usdPtr(500000)},
		},
	})
	if err != nil || reExh.Status != "complete" {
		t.Fatalf("re-exhaustion projection failed: %+v (%v)", reExh, err)
	}
	assertCarryforwardReconciliation(t, reExh)
	if !reExh.Totals.Exhausted || reExh.Totals.ExhaustedTaxYear != 2028 {
		t.Fatalf("expected ExhaustedTaxYear=2028 after 2027 new loss, got %+v", reExh.Totals)
	}

	// Zero-loss baseline: Exhausted=true, ExhaustedTaxYear=0 (no loss existed).
	zeroRes, err := planning.ProjectCapitalLossCarryforward(ctx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear: 2026,
		Years:        2,
		FilingStatus: "head_of_household",
	})
	if err != nil || zeroRes.Status != "complete" {
		t.Fatalf("zero-loss projection failed: %+v (%v)", zeroRes, err)
	}
	assertCarryforwardReconciliation(t, zeroRes)
	if !zeroRes.Totals.Exhausted || zeroRes.Totals.ExhaustedTaxYear != 0 || zeroRes.OrdinaryLossDeductionCap.Cents() != 300000 {
		t.Fatalf("expected Exhausted=true ExhaustedTaxYear=0 cap=$3,000 for zero-loss HOH schedule, got %+v", zeroRes.Totals)
	}

	// Maximum supported startTaxYear=2200 with years=40 (through 2239).
	maxRes, err := planning.ProjectCapitalLossCarryforward(ctx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear:        2200,
		Years:               40,
		FilingStatus:        "head_of_household",
		OpeningLongTermLoss: planning.USDFromCents(600000),
	})
	if err != nil || maxRes.Status != "complete" {
		t.Fatalf("max-year projection failed: %+v (%v)", maxRes, err)
	}
	assertCarryforwardReconciliation(t, maxRes)
	if len(maxRes.Rows) != 40 || maxRes.Rows[0].TaxYear != 2200 || maxRes.Rows[39].TaxYear != 2239 || !maxRes.Totals.Exhausted || maxRes.Totals.ExhaustedTaxYear != 2201 {
		t.Fatalf("unexpected max-year boundary result: first=%d last=%d totals=%+v", maxRes.Rows[0].TaxYear, maxRes.Rows[39].TaxYear, maxRes.Totals)
	}
}

func TestProjectCapitalLossCarryforwardBaselinesZeroOverrideAndExcessGains(t *testing.T) {
	ctx := t.Context()
	usdPtr := func(cents int64) *planning.USD { u := planning.USDFromCents(cents); return &u }

	// Opening: $1,000.00 ST, $2,000.00 LT.
	// Annual baselines: $500.00 ST gains, $1,500.00 LT gains, $200.00 new ST loss, $0 new LT loss.
	// YearOverrides passed out of order (2028 before 2027):
	//   2026 (baseline): avail ST=$1,200, LT=$2,000; gains ST=$500, LT=$1,500.
	//     Same-char: ST->ST $500 (rem ST loss $700), LT->LT $1,500 (rem LT loss $500).
	//     Ordinary offset: ST $700 + LT $500 = $1,200 (< $3,000 cap) -> end $0/$0.
	//   2027 (override LT gain to explicit $0.00; ST gain inherits $500; new ST loss inherits $200):
	//     avail ST=$200, LT=$0; gains ST=$500, LT=$0.
	//     Same-char: ST->ST $200 -> taxable ST gain $300, ord offset $0, end $0/$0.
	//   2028 (override new ST loss to $0.00, ST gain to $1,000.00, LT gain inherits $1,500.00):
	//     avail $0/$0 -> taxable ST gain $1,000, taxable LT gain $1,500, ord offset $0, end $0/$0.
	res, err := planning.ProjectCapitalLossCarryforward(ctx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear:                 2026,
		Years:                        3,
		FilingStatus:                 "single",
		OpeningShortTermLoss:         planning.USDFromCents(100000),
		OpeningLongTermLoss:          planning.USDFromCents(200000),
		AnnualRealizedShortTermGains: planning.USDFromCents(50000),
		AnnualRealizedLongTermGains:  planning.USDFromCents(150000),
		AnnualNewShortTermLosses:     planning.USDFromCents(20000),
		YearOverrides: []planning.CapitalLossCarryforwardYearInput{
			{
				TaxYear:                2028,
				RealizedShortTermGains: usdPtr(100000),
				NewShortTermLosses:     usdPtr(0),
			},
			{
				TaxYear:               2027,
				RealizedLongTermGains: usdPtr(0),
			},
		},
	})
	if err != nil || res.Status != "complete" {
		t.Fatalf("baseline/override projection failed: %+v (%v)", res, err)
	}
	assertCarryforwardReconciliation(t, res)

	y1 := res.Rows[0]
	if y1.TaxYear != 2026 || y1.GainsOffset.Cents() != 200000 || y1.ShortTermOrdinaryOffset.Cents() != 70000 || y1.LongTermOrdinaryOffset.Cents() != 50000 || y1.EndingTotalLoss.Cents() != 0 {
		t.Fatalf("unexpected 2026 baseline row: %+v", y1)
	}
	y2 := res.Rows[1]
	if y2.TaxYear != 2027 || y2.RealizedLongTermGains.Cents() != 0 || y2.RealizedShortTermGains.Cents() != 50000 || y2.GainsOffset.Cents() != 20000 || y2.TaxableShortTermGain.Cents() != 30000 || y2.OrdinaryOffset.Cents() != 0 {
		t.Fatalf("unexpected 2027 zero-override row: %+v", y2)
	}
	y3 := res.Rows[2]
	if y3.TaxYear != 2028 || y3.NewShortTermLosses.Cents() != 0 || y3.TaxableShortTermGain.Cents() != 100000 || y3.TaxableLongTermGain.Cents() != 150000 || y3.OrdinaryOffset.Cents() != 0 {
		t.Fatalf("unexpected 2028 excess-gains row: %+v", y3)
	}
	if !res.Totals.Exhausted || res.Totals.ExhaustedTaxYear != 2027 {
		t.Fatalf("expected Exhausted=true ExhaustedTaxYear=2027 (last year with loss absorbed), got %+v", res.Totals)
	}
}

func TestProjectCapitalLossCarryforwardUnsupportedAndValidation(t *testing.T) {
	ctx := t.Context()

	// Unsupported tax year (< 2026) fails closed with structured issue.
	oldYear, err := planning.ProjectCapitalLossCarryforward(ctx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear:         2025,
		Years:                3,
		FilingStatus:         "single",
		OpeningShortTermLoss: planning.USDFromCents(500000),
	})
	if err != nil {
		t.Fatalf("expected unsupported result (not error) for 2025, got err=%v", err)
	}
	if oldYear.Status != "unsupported" || len(oldYear.Issues) != 1 || oldYear.Issues[0].Code != "unsupported_tax_year" || oldYear.Issues[0].Pointer != "/startTaxYear" || oldYear.Totals != nil || len(oldYear.Rows) != 0 {
		t.Fatalf("unexpected unsupported 2025 result: %+v", oldYear)
	}

	// Unsupported requiredTaxTreatments fails closed.
	excl, err := planning.ProjectCapitalLossCarryforward(ctx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear:          2026,
		Years:                 3,
		FilingStatus:          "single",
		RequiredTaxTreatments: []string{"state_tax", "negative_taxable_income_worksheet", "death_carryforward_expiration"},
	})
	if err != nil {
		t.Fatalf("expected unsupported result for requiredTaxTreatments, got err=%v", err)
	}
	if excl.Status != "unsupported" || len(excl.Issues) != 3 || excl.Issues[0].Code != "state_tax" || excl.Issues[1].Pointer != "/requiredTaxTreatments/1" || excl.Issues[2].Code != "death_carryforward_expiration" {
		t.Fatalf("unexpected exclusions result: %+v", excl)
	}
	if !slices.Equal(excl.Exclusions, []string{"state_tax", "negative_taxable_income_worksheet", "death_carryforward_expiration"}) {
		t.Fatalf("unexpected exclusions list: %v", excl.Exclusions)
	}

	// Context cancellation returns context.Canceled immediately.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := planning.ProjectCapitalLossCarryforward(canceledCtx, planning.CapitalLossCarryforwardRequest{
		StartTaxYear: 2026,
		Years:        2,
		FilingStatus: "single",
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Invalid requests return typed ErrInvalidInput.
	neg := planning.USDFromCents(-100)
	invalidCases := []struct {
		name string
		req  planning.CapitalLossCarryforwardRequest
	}{
		{"years_zero", planning.CapitalLossCarryforwardRequest{StartTaxYear: 2026, Years: 0, FilingStatus: "single"}},
		{"years_41", planning.CapitalLossCarryforwardRequest{StartTaxYear: 2026, Years: 41, FilingStatus: "single"}},
		{"bad_status", planning.CapitalLossCarryforwardRequest{StartTaxYear: 2026, Years: 2, FilingStatus: "trust"}},
		{"bad_start_year", planning.CapitalLossCarryforwardRequest{StartTaxYear: 1899, Years: 2, FilingStatus: "single"}},
		{"neg_opening_st", planning.CapitalLossCarryforwardRequest{StartTaxYear: 2026, Years: 2, FilingStatus: "single", OpeningShortTermLoss: neg}},
		{"unknown_treatment", planning.CapitalLossCarryforwardRequest{StartTaxYear: 2026, Years: 2, FilingStatus: "single", RequiredTaxTreatments: []string{"amt"}}},
		{"dup_treatment", planning.CapitalLossCarryforwardRequest{StartTaxYear: 2026, Years: 2, FilingStatus: "single", RequiredTaxTreatments: []string{"state_tax", "state_tax"}}},
		{"override_out_of_range", planning.CapitalLossCarryforwardRequest{StartTaxYear: 2026, Years: 2, FilingStatus: "single", YearOverrides: []planning.CapitalLossCarryforwardYearInput{{TaxYear: 2028}}}},
		{"override_duplicate_year", planning.CapitalLossCarryforwardRequest{StartTaxYear: 2026, Years: 2, FilingStatus: "single", YearOverrides: []planning.CapitalLossCarryforwardYearInput{{TaxYear: 2026}, {TaxYear: 2026}}}},
		{"override_neg_gain", planning.CapitalLossCarryforwardRequest{StartTaxYear: 2026, Years: 2, FilingStatus: "single", YearOverrides: []planning.CapitalLossCarryforwardYearInput{{TaxYear: 2026, RealizedLongTermGains: &neg}}}},
		{"override_bad_status", planning.CapitalLossCarryforwardRequest{StartTaxYear: 2026, Years: 2, FilingStatus: "single", YearOverrides: []planning.CapitalLossCarryforwardYearInput{{TaxYear: 2026, FilingStatus: "invalid"}}}},
	}
	for _, tc := range invalidCases {
		if _, err := planning.ProjectCapitalLossCarryforward(ctx, tc.req); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("%s: expected ErrInvalidInput, got %v", tc.name, err)
		}
	}

	// Unknown JSON field rejected by strict UnmarshalJSON.
	var decoded planning.CapitalLossCarryforwardRequest
	if err := json.Unmarshal([]byte(`{"startTaxYear":2026,"years":3,"filingStatus":"single","unknownField":1}`), &decoded); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unknown JSON field, got %v", err)
	}
}
