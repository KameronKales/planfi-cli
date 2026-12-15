package planning

import (
	"context"
	"encoding/json"
	"testing"
)

func assertIntPtrEqual(t *testing.T, label string, got *int, want int) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("%s = %v, want %d", label, got, want)
	}
}

func assertIntPtrNil(t *testing.T, label string, got *int) {
	t.Helper()
	if got != nil {
		t.Fatalf("%s = %d, want nil", label, *got)
	}
}

func TestComparePensionElections_CaseA_LumpSumIRAAndAllThreeCells(t *testing.T) {
	req := PensionElectionRequest{
		CommencementYear: 2026,
		Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 85},
		Spouse:           &PensionParticipant{BirthDate: "1963-06-10", DeathAge: 93},
		Options: []PensionAnnuityOption{
			{ID: "single_life", Label: "Single Life", MonthlyBenefit: USDFromCents(2400_00), SurvivorPctBps: 0, ColaBps: 0},
			{ID: "js_50", Label: "50% Joint & Survivor", MonthlyBenefit: USDFromCents(2100_00), SurvivorPctBps: 5000, ColaBps: 0},
			{ID: "js_100", Label: "100% Joint & Survivor", MonthlyBenefit: USDFromCents(1900_00), SurvivorPctBps: 10000, ColaBps: 0},
		},
		LumpSum:                     pensionUSDPtr(400000_00),
		AnnualReturnBps:             pensionIntPtr(500),
		DiscountRateBps:             pensionIntPtr(400),
		InflationBps:                pensionIntPtr(0),
		TerminalPretaxTaxRateBps:    pensionIntPtr(2200),
		OtherOrdinaryIncome:         pensionUSDPtr(50000_00),
		SurvivorOtherOrdinaryIncome: pensionUSDPtr(35000_00),
		IncludeYearlySchedule:       true,
		LongevityPairs: []PensionLongevityPair{
			{PrimaryDeathAge: 85, SpouseDeathAge: pensionIntPtr(93)},
			{PrimaryDeathAge: 72, SpouseDeathAge: pensionIntPtr(72)},
			{PrimaryDeathAge: 95, SpouseDeathAge: pensionIntPtr(95)},
		},
	}

	res, err := ComparePensionElections(context.Background(), req)
	if err != nil {
		t.Fatalf("ComparePensionElections failed: %v", err)
	}
	if res.Status != "complete" || res.Baseline == nil {
		t.Fatalf("unexpected status/baseline: %+v", res)
	}

	// --- Cell (85, 93) baseline ---
	base := *res.Baseline
	if len(base.Options) != 4 {
		t.Fatalf("baseline options len = %d, want 4 (3 annuities + lump_sum_ira_rollover)", len(base.Options))
	}
	if base.BestOptionID != PensionOptionIDLumpSumIRARollover ||
		base.BestAfterTaxPresentValue != USDFromCents(392460_18) {
		t.Fatalf("baseline best = (%q, %s), want (lump_sum_ira_rollover, 392460.18)", base.BestOptionID, base.BestAfterTaxPresentValue)
	}

	ira85 := findPensionOption(t, base, PensionOptionIDLumpSumIRARollover)
	if ira85.Kind != PensionOptionKindLumpSumIRARollover ||
		ira85.SurvivorPctBps != nil || ira85.ColaBps != nil ||
		ira85.LumpSumComparison != nil || ira85.BreakEvenVsSingleLife != nil {
		t.Fatalf("unexpected lump_sum_ira_rollover metadata: %+v", ira85)
	}
	if ira85.CumulativeAfterTaxCashFlow != USDFromCents(589638_86) ||
		ira85.TerminalPretaxBalance != USDFromCents(65216_97) ||
		ira85.TerminalAfterTaxBequest != USDFromCents(50869_24) ||
		ira85.TotalAfterTaxValue != USDFromCents(589638_86+50869_24) ||
		ira85.AfterTaxPresentValue != USDFromCents(392460_18) ||
		ira85.AfterTaxPVAdvantageVsBest != USDFromCents(0) {
		t.Fatalf("baseline lump_sum_ira_rollover = (cumNet=%s termBal=%s termBeq=%s total=%s pv=%s adv=%s), want (589638.86, 65216.97, 50869.24, 640508.10, 392460.18, 0.00)",
			ira85.CumulativeAfterTaxCashFlow, ira85.TerminalPretaxBalance, ira85.TerminalAfterTaxBequest,
			ira85.TotalAfterTaxValue, ira85.AfterTaxPresentValue, ira85.AfterTaxPVAdvantageVsBest)
	}
	if len(ira85.YearlyRows) != 31 { // 2026..2056 inclusive
		t.Fatalf("baseline IRA yearlyRows len = %d, want 31", len(ira85.YearlyRows))
	}
	for i, row := range ira85.YearlyRows {
		if row.RequiredRMD == nil || row.ShortfallAfterTax == nil {
			t.Fatalf("baseline IRA row[%d] (%d) missing requiredRmd or shortfallAfterTax", i, row.CalendarYear)
		}
		if *row.ShortfallAfterTax != USDFromCents(0) {
			t.Fatalf("baseline IRA row[%d] (%d) unexpected shortfall %s", i, row.CalendarYear, *row.ShortfallAfterTax)
		}
	}

	// Matrix cells omit yearlyRows even for lump_sum_ira_rollover.
	for ci, cell := range res.LongevityMatrix {
		iraCell := findPensionOption(t, cell, PensionOptionIDLumpSumIRARollover)
		if len(iraCell.YearlyRows) != 0 {
			t.Fatalf("longevityMatrix[%d] lump_sum_ira_rollover unexpectedly populated yearlyRows", ci)
		}
	}

	// Per-annuity lumpSumComparison in (85, 93).
	sl85 := findPensionOption(t, base, "single_life")
	if sl85.LumpSumComparison == nil {
		t.Fatal("single_life lumpSumComparison is nil")
	}
	assertIntPtrEqual(t, "(85,93) single_life preTaxImpliedIrrBps", sl85.LumpSumComparison.PreTaxImpliedIRRBps, 411)
	assertIntPtrEqual(t, "(85,93) single_life iraReplicationReturnBps", sl85.LumpSumComparison.IRAReplicationReturnBps, 411)
	assertIntPtrEqual(t, "(85,93) single_life cumulativePreTaxBreakEvenAge", sl85.LumpSumComparison.CumulativePreTaxBreakEvenAge, 78)
	assertIntPtrNil(t, "(85,93) single_life lumpSumDepletionAge", sl85.LumpSumComparison.LumpSumDepletionAge)
	assertIntPtrNil(t, "(85,93) single_life lumpSumDepletionYear", sl85.LumpSumComparison.LumpSumDepletionYear)
	if sl85.LumpSumComparison.TerminalIRABalanceIfMatched != USDFromCents(65216_97) ||
		sl85.LumpSumComparison.TerminalIRAAfterTaxBequestIfMatched != USDFromCents(50869_24) ||
		sl85.LumpSumComparison.AfterTaxPVDeltaVsMatchedIRA != USDFromCents(358822_49-392460_18) {
		t.Fatalf("(85,93) single_life lumpSumComparison = %+v", sl85.LumpSumComparison)
	}

	// Verify nullable depletion fields serialize explicitly as JSON null.
	rawComp, err := json.Marshal(sl85.LumpSumComparison)
	if err != nil {
		t.Fatalf("marshal lumpSumComparison: %v", err)
	}
	var compObj map[string]json.RawMessage
	if err := json.Unmarshal(rawComp, &compObj); err != nil {
		t.Fatalf("unmarshal lumpSumComparison: %v", err)
	}
	if string(compObj["lumpSumDepletionAge"]) != "null" || string(compObj["lumpSumDepletionYear"]) != "null" {
		t.Fatalf("expected explicit JSON null for depletion fields, got %s", rawComp)
	}

	j50_85 := findPensionOption(t, base, "js_50")
	if j50_85.LumpSumComparison == nil {
		t.Fatal("js_50 lumpSumComparison is nil")
	}
	assertIntPtrEqual(t, "(85,93) js_50 preTaxImpliedIrrBps", j50_85.LumpSumComparison.PreTaxImpliedIRRBps, 396)
	assertIntPtrEqual(t, "(85,93) js_50 iraReplicationReturnBps", j50_85.LumpSumComparison.IRAReplicationReturnBps, 396)
	assertIntPtrEqual(t, "(85,93) js_50 cumulativePreTaxBreakEvenAge", j50_85.LumpSumComparison.CumulativePreTaxBreakEvenAge, 80)
	assertIntPtrNil(t, "(85,93) js_50 lumpSumDepletionAge", j50_85.LumpSumComparison.LumpSumDepletionAge)

	j100_85 := findPensionOption(t, base, "js_100")
	if j100_85.LumpSumComparison == nil {
		t.Fatal("js_100 lumpSumComparison is nil")
	}
	assertIntPtrEqual(t, "(85,93) js_100 preTaxImpliedIrrBps", j100_85.LumpSumComparison.PreTaxImpliedIRRBps, 402)
	assertIntPtrEqual(t, "(85,93) js_100 iraReplicationReturnBps", j100_85.LumpSumComparison.IRAReplicationReturnBps, 402)
	assertIntPtrEqual(t, "(85,93) js_100 cumulativePreTaxBreakEvenAge", j100_85.LumpSumComparison.CumulativePreTaxBreakEvenAge, 82)
	assertIntPtrNil(t, "(85,93) js_100 lumpSumDepletionAge", j100_85.LumpSumComparison.LumpSumDepletionAge)

	// --- Cell (72, 72) early death: negative IRRs, null break-even, IRA winner ---
	cell72 := res.LongevityMatrix[1]
	if cell72.BestOptionID != PensionOptionIDLumpSumIRARollover ||
		cell72.BestAfterTaxPresentValue != USDFromCents(355961_05) {
		t.Fatalf("cell (72,72) best = (%q, %s), want (lump_sum_ira_rollover, 355961.05)", cell72.BestOptionID, cell72.BestAfterTaxPresentValue)
	}
	ira72 := findPensionOption(t, cell72, PensionOptionIDLumpSumIRARollover)
	if ira72.TerminalPretaxBalance != USDFromCents(348354_55) ||
		ira72.TerminalAfterTaxBequest != USDFromCents(271716_55) ||
		ira72.AfterTaxPresentValue != USDFromCents(355961_05) {
		t.Fatalf("cell (72,72) IRA = (termBal=%s termBeq=%s pv=%s), want (348354.55, 271716.55, 355961.05)",
			ira72.TerminalPretaxBalance, ira72.TerminalAfterTaxBequest, ira72.AfterTaxPresentValue)
	}

	wantNegIRRs := []struct {
		id  string
		irr int
	}{
		{"single_life", -1086},
		{"js_50", -992},
		{"js_100", -910},
	}
	for _, w := range wantNegIRRs {
		opt := findPensionOption(t, cell72, w.id)
		if opt.LumpSumComparison == nil {
			t.Fatalf("cell (72,72) %s lumpSumComparison is nil", w.id)
		}
		assertIntPtrEqual(t, "(72,72) "+w.id+" preTaxImpliedIrrBps", opt.LumpSumComparison.PreTaxImpliedIRRBps, w.irr)
		assertIntPtrEqual(t, "(72,72) "+w.id+" iraReplicationReturnBps", opt.LumpSumComparison.IRAReplicationReturnBps, w.irr)
		assertIntPtrNil(t, "(72,72) "+w.id+" cumulativePreTaxBreakEvenAge", opt.LumpSumComparison.CumulativePreTaxBreakEvenAge)
		assertIntPtrNil(t, "(72,72) "+w.id+" lumpSumDepletionAge", opt.LumpSumComparison.LumpSumDepletionAge)
	}

	// --- Cell (95, 95) extreme longevity: depletion at age 89, single_life winner ---
	cell95 := res.LongevityMatrix[2]
	if cell95.BestOptionID != "single_life" ||
		cell95.BestAfterTaxPresentValue != USDFromCents(449763_46) {
		t.Fatalf("cell (95,95) best = (%q, %s), want (single_life, 449763.46)", cell95.BestOptionID, cell95.BestAfterTaxPresentValue)
	}
	sl95 := findPensionOption(t, cell95, "single_life")
	if sl95.LumpSumComparison == nil {
		t.Fatal("cell (95,95) single_life lumpSumComparison is nil")
	}
	assertIntPtrEqual(t, "(95,95) single_life preTaxImpliedIrrBps", sl95.LumpSumComparison.PreTaxImpliedIRRBps, 603)
	assertIntPtrEqual(t, "(95,95) single_life iraReplicationReturnBps", sl95.LumpSumComparison.IRAReplicationReturnBps, 603)
	assertIntPtrEqual(t, "(95,95) single_life lumpSumDepletionAge", sl95.LumpSumComparison.LumpSumDepletionAge, 89)
	assertIntPtrEqual(t, "(95,95) single_life lumpSumDepletionYear", sl95.LumpSumComparison.LumpSumDepletionYear, 2050)
	if sl95.LumpSumComparison.TerminalIRABalanceIfMatched != USDFromCents(0) ||
		sl95.LumpSumComparison.TerminalIRAAfterTaxBequestIfMatched != USDFromCents(0) ||
		sl95.LumpSumComparison.AfterTaxPVDeltaVsMatchedIRA != USDFromCents(56854_66) {
		t.Fatalf("cell (95,95) single_life lumpSumComparison = %+v", sl95.LumpSumComparison)
	}
	ira95 := findPensionOption(t, cell95, PensionOptionIDLumpSumIRARollover)
	if ira95.AfterTaxPresentValue != USDFromCents(392908_80) ||
		ira95.AfterTaxPVAdvantageVsBest != USDFromCents(-56854_66) {
		t.Fatalf("cell (95,95) IRA = (pv=%s adv=%s), want (392908.80, -56854.66)",
			ira95.AfterTaxPresentValue, ira95.AfterTaxPVAdvantageVsBest)
	}
}

func TestComparePensionElections_CaseD_TableIIAndSpousalTreatAsOwnRMDs(t *testing.T) {
	req := PensionElectionRequest{
		CommencementYear: 2026,
		Primary:          PensionParticipant{BirthDate: "1953-04-01", DeathAge: 85},
		Spouse:           &PensionParticipant{BirthDate: "1968-04-01", DeathAge: 85},
		Options: []PensionAnnuityOption{
			{ID: "level_js50", MonthlyBenefit: USDFromCents(1875_07), SurvivorPctBps: 5000, ColaBps: 0},
			{ID: "cola_js50", MonthlyBenefit: USDFromCents(1550_07), SurvivorPctBps: 5000, ColaBps: 250},
		},
		LumpSum:                     pensionUSDPtr(250000_03),
		DiscountRateBps:             pensionIntPtr(400),
		InflationBps:                pensionIntPtr(0),
		OtherOrdinaryIncome:         pensionUSDPtr(40000_00),
		SurvivorOtherOrdinaryIncome: pensionUSDPtr(25000_00),
		IncludeYearlySchedule:       true,
	}

	res, err := ComparePensionElections(context.Background(), req)
	if err != nil {
		t.Fatalf("Case D failed: %v", err)
	}
	base := *res.Baseline
	ira := findPensionOption(t, base, PensionOptionIDLumpSumIRARollover)
	if len(ira.YearlyRows) != 28 { // 2026..2053 inclusive
		t.Fatalf("Case D IRA yearlyRows len = %d, want 28", len(ira.YearlyRows))
	}

	rowByYear := make(map[int]PensionYearlyRow, len(ira.YearlyRows))
	for _, r := range ira.YearlyRows {
		rowByYear[r.CalendarYear] = r
	}

	// 2026: Table II (primary 73, spouse 58, divisor 30.1) -> $250,000.03 / 30.1 = $8,305.65.
	r2026 := rowByYear[2026]
	if r2026.RequiredRMD == nil || *r2026.RequiredRMD != USDFromCents(8305_65) {
		t.Fatalf("Case D 2026 RMD = %v, want 8305.65", r2026.RequiredRMD)
	}

	// 2038: final year primary alive (primary 85, spouse 70, Table II) -> $4,657.20.
	r2038 := rowByYear[2038]
	if r2038.RequiredRMD == nil || *r2038.RequiredRMD != USDFromCents(4657_20) {
		t.Fatalf("Case D 2038 RMD = %v, want 4657.20", r2038.RequiredRMD)
	}

	// 2039..2042: spousal treat-as-own (IRC §408(d)(3)(C)), spouse ages 71..74 < 75 -> $0.00 RMD.
	for yr := 2039; yr <= 2042; yr++ {
		r := rowByYear[yr]
		if r.PrimaryAlive || r.SpouseAlive == nil || !*r.SpouseAlive {
			t.Fatalf("Case D %d liveness mismatch: %+v", yr, r)
		}
		if r.RequiredRMD == nil || *r.RequiredRMD != USDFromCents(0) {
			t.Fatalf("Case D %d spousal treat-as-own RMD = %v, want 0.00", yr, r.RequiredRMD)
		}
	}

	// 2043: spouse reaches age 75 -> Table III resumption -> $1,628.68.
	r2043 := rowByYear[2043]
	if r2043.RequiredRMD == nil || *r2043.RequiredRMD != USDFromCents(1628_68) {
		t.Fatalf("Case D 2043 Table III resumption RMD = %v, want 1628.68", r2043.RequiredRMD)
	}

	// Verify per-annuity lumpSumComparison consistency with standalone IRA on benchmark level_js50.
	lvl := findPensionOption(t, base, "level_js50")
	if lvl.LumpSumComparison == nil {
		t.Fatal("Case D level_js50 lumpSumComparison is nil")
	}
	if lvl.LumpSumComparison.TerminalIRABalanceIfMatched != ira.TerminalPretaxBalance ||
		lvl.LumpSumComparison.TerminalIRAAfterTaxBequestIfMatched != ira.TerminalAfterTaxBequest ||
		lvl.LumpSumComparison.AfterTaxPVDeltaVsMatchedIRA != USDFromCents(lvl.AfterTaxPresentValue.Cents()-ira.AfterTaxPresentValue.Cents()) {
		t.Fatalf("Case D level_js50 lumpSumComparison mismatch vs standalone IRA: comp=%+v ira=%+v", lvl.LumpSumComparison, ira)
	}
}

func TestComparePensionElections_IRRDepletionDualityInvariant(t *testing.T) {
	// Single retiree age 65 (born 1961, RMD start age 75) dying at age 74 -> zero
	// forced excess RMDs throughout 2026..2035 (10 years). At annualReturnBps ==
	// iraReplicationReturnBps - 1 the matched IRA must deplete; at +1 it must survive
	// with positive terminal balance.
	baseReq := func(returnBps int) PensionElectionRequest {
		return PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 74},
			Options: []PensionAnnuityOption{
				{ID: "single_life", MonthlyBenefit: USDFromCents(2400_00), SurvivorPctBps: 0, ColaBps: 0},
			},
			LumpSum:                  pensionUSDPtr(222385_95), // Exact PV of $28,800/yr for 10 yrs at 5.00%
			AnnualReturnBps:          pensionIntPtr(returnBps),
			DiscountRateBps:          pensionIntPtr(400),
			InflationBps:             pensionIntPtr(0),
			TerminalPretaxTaxRateBps: pensionIntPtr(2200),
			OtherOrdinaryIncome:      pensionUSDPtr(40000_00),
		}
	}

	resExact, err := ComparePensionElections(context.Background(), baseReq(500))
	if err != nil {
		t.Fatalf("duality exact failed: %v", err)
	}
	slExact := findPensionOption(t, *resExact.Baseline, "single_life")
	assertIntPtrEqual(t, "duality preTaxImpliedIrrBps", slExact.LumpSumComparison.PreTaxImpliedIRRBps, 500)
	assertIntPtrEqual(t, "duality iraReplicationReturnBps", slExact.LumpSumComparison.IRAReplicationReturnBps, 500)
	// Exact-cent rounding across 10 compounding years leaves within $0.10 of $0.00.
	if slExact.LumpSumComparison.TerminalIRABalanceIfMatched.Cents() > 10 {
		t.Fatalf("at exact IRR return (500 bps), terminal IRA balance = %s, want near $0.00",
			slExact.LumpSumComparison.TerminalIRABalanceIfMatched)
	}

	// Below IRR by 1 bps (499 bps) -> must deplete in final year (age 74, year 2035).
	resBelow, err := ComparePensionElections(context.Background(), baseReq(499))
	if err != nil {
		t.Fatalf("duality below failed: %v", err)
	}
	slBelow := findPensionOption(t, *resBelow.Baseline, "single_life")
	assertIntPtrEqual(t, "below IRR depletionAge", slBelow.LumpSumComparison.LumpSumDepletionAge, 74)
	assertIntPtrEqual(t, "below IRR depletionYear", slBelow.LumpSumComparison.LumpSumDepletionYear, 2035)
	if slBelow.LumpSumComparison.TerminalIRABalanceIfMatched != USDFromCents(0) {
		t.Fatalf("below IRR terminal balance = %s, want 0.00", slBelow.LumpSumComparison.TerminalIRABalanceIfMatched)
	}

	// Above IRR by 1 bps (501 bps) -> must survive with zero shortfall and positive terminal balance.
	resAbove, err := ComparePensionElections(context.Background(), baseReq(501))
	if err != nil {
		t.Fatalf("duality above failed: %v", err)
	}
	slAbove := findPensionOption(t, *resAbove.Baseline, "single_life")
	assertIntPtrNil(t, "above IRR depletionAge", slAbove.LumpSumComparison.LumpSumDepletionAge)
	assertIntPtrNil(t, "above IRR depletionYear", slAbove.LumpSumComparison.LumpSumDepletionYear)
	if slAbove.LumpSumComparison.TerminalIRABalanceIfMatched.Cents() <= 0 {
		t.Fatalf("above IRR terminal balance = %s, want > $0.00", slAbove.LumpSumComparison.TerminalIRABalanceIfMatched)
	}
}

func TestComparePensionElections_LumpSumEdgeCasesAndBenchmarkSelection(t *testing.T) {
	// 1. Out-of-bounds IRR returns nil (> 100000 bps and < -9999 bps).
	t.Run("irr out of bounds returns null", func(t *testing.T) {
		// Huge monthly benefit vs $1.00 lump sum -> IRR > 100000 bps -> nil.
		reqHigh := PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 65},
			Options: []PensionAnnuityOption{
				{ID: "single_life", MonthlyBenefit: USDFromCents(1000_00)},
			},
			LumpSum: pensionUSDPtr(1_00),
		}
		resHigh, err := ComparePensionElections(context.Background(), reqHigh)
		if err != nil {
			t.Fatalf("high IRR failed: %v", err)
		}
		compHigh := findPensionOption(t, *resHigh.Baseline, "single_life").LumpSumComparison
		assertIntPtrNil(t, "high preTaxImpliedIrrBps", compHigh.PreTaxImpliedIRRBps)
		assertIntPtrNil(t, "high iraReplicationReturnBps", compHigh.IRAReplicationReturnBps)

		// Tiny monthly benefit vs $100,000,000.00 lump sum over 1 year -> IRR < -9999 bps -> nil.
		reqLow := PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 65},
			Options: []PensionAnnuityOption{
				{ID: "single_life", MonthlyBenefit: USDFromCents(1)},
			},
			LumpSum: pensionUSDPtr(100000000_00),
		}
		resLow, err := ComparePensionElections(context.Background(), reqLow)
		if err != nil {
			t.Fatalf("low IRR failed: %v", err)
		}
		compLow := findPensionOption(t, *resLow.Baseline, "single_life").LumpSumComparison
		assertIntPtrNil(t, "low preTaxImpliedIrrBps", compLow.PreTaxImpliedIRRBps)
		assertIntPtrNil(t, "low iraReplicationReturnBps", compLow.IRAReplicationReturnBps)
	})

	// 2. Custom benchmarkOptionId directs standalone lump_sum_ira_rollover to match that option.
	t.Run("custom benchmarkOptionId matches selected annuity", func(t *testing.T) {
		req := PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 85},
			Spouse:           &PensionParticipant{BirthDate: "1963-06-10", DeathAge: 93},
			Options: []PensionAnnuityOption{
				{ID: "single_life", MonthlyBenefit: USDFromCents(2400_00), SurvivorPctBps: 0},
				{ID: "js_100", MonthlyBenefit: USDFromCents(1900_00), SurvivorPctBps: 10000},
			},
			BenchmarkOptionID:           "js_100",
			LumpSum:                     pensionUSDPtr(400000_00),
			OtherOrdinaryIncome:         pensionUSDPtr(50000_00),
			SurvivorOtherOrdinaryIncome: pensionUSDPtr(35000_00),
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("custom benchmark failed: %v", err)
		}
		if res.RuleSummary.BenchmarkOptionID != "js_100" {
			t.Fatalf("benchmarkOptionId = %q, want js_100", res.RuleSummary.BenchmarkOptionID)
		}
		ira := findPensionOption(t, *res.Baseline, PensionOptionIDLumpSumIRARollover)
		j100 := findPensionOption(t, *res.Baseline, "js_100")
		if ira.TerminalPretaxBalance != j100.LumpSumComparison.TerminalIRABalanceIfMatched ||
			ira.TerminalAfterTaxBequest != j100.LumpSumComparison.TerminalIRAAfterTaxBequestIfMatched ||
			j100.LumpSumComparison.AfterTaxPVDeltaVsMatchedIRA != USDFromCents(j100.AfterTaxPresentValue.Cents()-ira.AfterTaxPresentValue.Cents()) {
			t.Fatalf("standalone IRA did not match benchmark js_100: ira=%+v comp=%+v", ira, j100.LumpSumComparison)
		}
	})

	// 3. Exact PV tie between annuity and lump_sum_ira_rollover -> annuity wins tie-break.
	t.Run("exact PV tie prefers annuity over lump_sum_ira_rollover", func(t *testing.T) {
		// 1-year horizon (age 65 -> 65), 0% return, 0% terminal tax, 0% discount, lumpSum == annual gross.
		// Annuity pays $24,000 gross in year 0, IRA withdraws $24,000 gross in year 0, ending balance $0.
		// Both have identical after-tax PV -> annuity must beat lump_sum_ira_rollover.
		req := PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 65},
			Options: []PensionAnnuityOption{
				{ID: "single_life", MonthlyBenefit: USDFromCents(2000_00)},
			},
			LumpSum:                  pensionUSDPtr(24000_00),
			AnnualReturnBps:          pensionIntPtr(0),
			DiscountRateBps:          pensionIntPtr(0),
			TerminalPretaxTaxRateBps: pensionIntPtr(0),
			OtherOrdinaryIncome:      pensionUSDPtr(50000_00),
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("tie-break failed: %v", err)
		}
		sl := findPensionOption(t, *res.Baseline, "single_life")
		ira := findPensionOption(t, *res.Baseline, PensionOptionIDLumpSumIRARollover)
		if sl.AfterTaxPresentValue != ira.AfterTaxPresentValue {
			t.Fatalf("expected exact PV tie: sl=%s ira=%s", sl.AfterTaxPresentValue, ira.AfterTaxPresentValue)
		}
		if res.Baseline.BestOptionID != "single_life" {
			t.Fatalf("bestOptionId = %q, want single_life on exact cent tie with lump_sum_ira_rollover", res.Baseline.BestOptionID)
		}
		assertIntPtrEqual(t, "exact 1-year zero-return IRR", sl.LumpSumComparison.PreTaxImpliedIRRBps, 0)
	})

	// 4. When spouse dies before primary (>10 yr younger), primary RMD switches from Table II to Table III.
	t.Run("spouse dies before primary switches RMD from Table II to Table III", func(t *testing.T) {
		// Primary born 1953 (age 73 in 2026), dies age 75 (2028).
		// Spouse born 1968 (age 58 in 2026, 15 yrs younger), dies age 58 (2026).
		// 2026: spouse alive through year of death -> Table II (73, 58) divisor 30.1 -> $250,000.00 / 30.1 = $8,305.65.
		// 2027: spouse dead -> Table III (primary age 74) divisor 25.5.
		req := PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1953-04-01", DeathAge: 75},
			Spouse:           &PensionParticipant{BirthDate: "1968-04-01", DeathAge: 58},
			Options: []PensionAnnuityOption{
				{ID: "small_annuity", MonthlyBenefit: USDFromCents(100_00)},
			},
			LumpSum:               pensionUSDPtr(250000_00),
			AnnualReturnBps:       pensionIntPtr(0),
			IncludeYearlySchedule: true,
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("spouse-dies-first RMD failed: %v", err)
		}
		ira := findPensionOption(t, *res.Baseline, PensionOptionIDLumpSumIRARollover)
		if len(ira.YearlyRows) != 3 {
			t.Fatalf("yearlyRows len = %d, want 3", len(ira.YearlyRows))
		}
		// 2026: Table II (73, 58) divisor 30.1 -> 25000000 * 10 / 301 = 830564.78 -> $8,305.65.
		if *ira.YearlyRows[0].RequiredRMD != USDFromCents(8305_65) {
			t.Fatalf("2026 RMD = %s, want 8305.65 (Table II)", *ira.YearlyRows[0].RequiredRMD)
		}
		// Ending balance 2026 (0% return, RMD > annuity net): $250,000.00 - $8,305.65 = $241,694.35.
		// 2027: Table III (age 74) divisor 25.5 -> 24169435 * 10 / 255 = 947820.98 -> $9,478.21.
		if *ira.YearlyRows[1].RequiredRMD != USDFromCents(9478_21) {
			t.Fatalf("2027 RMD = %s, want 9478.21 (Table III after spouse death)", *ira.YearlyRows[1].RequiredRMD)
		}
	})
}

func TestComparePensionElections_CaseC_EarlyRetiree72tAndRuleOf55(t *testing.T) {
	makeReq := func(separatedAtOrAfter55 bool) PensionElectionRequest {
		return PensionElectionRequest{
			CommencementYear:        2026,
			Primary:                 PensionParticipant{BirthDate: "1970-08-15", DeathAge: 85},
			Options:                 []PensionAnnuityOption{{ID: "single_life", Label: "Single Life", MonthlyBenefit: USDFromCents(1500_00)}},
			LumpSum:                 pensionUSDPtr(300000_00),
			IncludeTaxableCashOut:   true,
			SeparatedAtOrAfterAge55: separatedAtOrAfter55,
			AnnualReturnBps:         pensionIntPtr(500),
			DiscountRateBps:         pensionIntPtr(400),
			InflationBps:            pensionIntPtr(0),
			OtherOrdinaryIncome:     pensionUSDPtr(20000_00),
			IncludeYearlySchedule:   true,
		}
	}

	variants := []struct {
		name             string
		separated55      bool
		wantRuleOf55     bool
		wantPenaltyCents int64
		wantSettlement   int64
		wantNetProceeds  int64
	}{
		{
			name:             "C1_separatedAtOrAfterAge55_true",
			separated55:      true,
			wantRuleOf55:     true,
			wantPenaltyCents: 0,
			wantSettlement:   14744_25,
			wantNetProceeds:  225255_75,
		},
		{
			name:             "C2_separatedAtOrAfterAge55_false",
			separated55:      false,
			wantRuleOf55:     false,
			wantPenaltyCents: 30000_00,
			wantSettlement:   44744_25,
			wantNetProceeds:  195255_75,
		},
	}

	for _, tc := range variants {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ComparePensionElections(context.Background(), makeReq(tc.separated55))
			if err != nil {
				t.Fatalf("ComparePensionElections(%s) failed: %v", tc.name, err)
			}
			if res.Status != "complete" || res.Baseline == nil {
				t.Fatalf("unexpected status/baseline: %+v", res)
			}

			base := *res.Baseline
			if len(base.Options) != 3 {
				t.Fatalf("baseline options len = %d, want 3 (single_life, lump_sum_ira_rollover, lump_sum_taxable_cashout)", len(base.Options))
			}
			if base.BestOptionID != PensionOptionIDLumpSumIRARollover ||
				base.BestAfterTaxPresentValue != USDFromCents(292957_63) {
				t.Fatalf("baseline best = (%q, %s), want (lump_sum_ira_rollover, 292957.63)", base.BestOptionID, base.BestAfterTaxPresentValue)
			}

			// 1. single_life (invariant across C1 and C2)
			sl := findPensionOption(t, base, "single_life")
			if sl.CumulativeAfterTaxCashFlow != USDFromCents(481161_00) ||
				sl.AfterTaxPresentValue != USDFromCents(277249_58) ||
				sl.CumulativeEarlyPenalty != USDFromCents(0) {
				t.Fatalf("single_life = (cumNet=%s pv=%s cumPen=%s), want (481161.00, 277249.58, 0.00)",
					sl.CumulativeAfterTaxCashFlow, sl.AfterTaxPresentValue, sl.CumulativeEarlyPenalty)
			}
			if sl.LumpSumComparison == nil {
				t.Fatal("single_life lumpSumComparison is nil")
			}
			assertIntPtrEqual(t, "single_life preTaxImpliedIrrBps", sl.LumpSumComparison.PreTaxImpliedIRRBps, 431)
			assertIntPtrEqual(t, "single_life iraReplicationReturnBps", sl.LumpSumComparison.IRAReplicationReturnBps, 454)

			// 2. lump_sum_ira_rollover (invariant across C1 and C2 — Rule of 55 NEVER exempts IRA)
			ira := findPensionOption(t, base, PensionOptionIDLumpSumIRARollover)
			if ira.CumulativeEarlyPenalty != USDFromCents(8123_08) ||
				ira.TerminalPretaxBalance != USDFromCents(65317_24) ||
				ira.AfterTaxPresentValue != USDFromCents(292957_63) ||
				ira.AfterTaxPVAdvantageVsBest != USDFromCents(0) {
				t.Fatalf("lump_sum_ira_rollover = (cumPen=%s termBal=%s pv=%s adv=%s), want (8123.08, 65317.24, 292957.63, 0.00)",
					ira.CumulativeEarlyPenalty, ira.TerminalPretaxBalance, ira.AfterTaxPresentValue, ira.AfterTaxPVAdvantageVsBest)
			}
			if len(ira.YearlyRows) != 30 { // 2026..2055 inclusive
				t.Fatalf("IRA yearlyRows len = %d, want 30", len(ira.YearlyRows))
			}
			// 2026..2029: pre-59.5 -> gross $20,307.69, tax $2,266.92, penalty $2,030.77, net $16,010.00.
			for i := 0; i < 4; i++ {
				row := ira.YearlyRows[i]
				if row.CalendarYear != 2026+i ||
					row.GrossCashFlow != USDFromCents(20307_69) ||
					row.IncrementalFederalTax != USDFromCents(2266_92) ||
					row.EarlyWithdrawalPenalty != USDFromCents(2030_77) ||
					row.AfterTaxCashFlow != USDFromCents(16010_00) {
					t.Fatalf("IRA row[%d] (%d) = (gross=%s tax=%s pen=%s net=%s), want (20307.69, 2266.92, 2030.77, 16010.00)",
						i, row.CalendarYear, row.GrossCashFlow, row.IncrementalFederalTax, row.EarlyWithdrawalPenalty, row.AfterTaxCashFlow)
				}
			}
			// 2030+: turns 59.5 on 2030-02-15 -> 0% penalty, gross drops to $18,000.00 (until RMDs).
			row2030 := ira.YearlyRows[4]
			if row2030.CalendarYear != 2030 ||
				row2030.EarlyWithdrawalPenalty != USDFromCents(0) ||
				row2030.GrossCashFlow != USDFromCents(18000_00) {
				t.Fatalf("IRA 2030 row = (gross=%s pen=%s), want (18000.00, 0.00)",
					row2030.GrossCashFlow, row2030.EarlyWithdrawalPenalty)
			}
			for i := 4; i < len(ira.YearlyRows); i++ {
				if ira.YearlyRows[i].EarlyWithdrawalPenalty != USDFromCents(0) {
					t.Fatalf("IRA year %d unexpected early penalty %s", ira.YearlyRows[i].CalendarYear, ira.YearlyRows[i].EarlyWithdrawalPenalty)
				}
			}

			// 3. lump_sum_taxable_cashout
			co := findPensionOption(t, base, PensionOptionIDLumpSumTaxableCashOut)
			if co.Kind != PensionOptionKindLumpSumTaxableCashOut ||
				co.SurvivorPctBps != nil || co.ColaBps != nil ||
				co.LumpSumComparison != nil || co.BreakEvenVsSingleLife != nil {
				t.Fatalf("unexpected cash-out metadata: %+v", co)
			}
			if co.CumulativePreTaxCashFlow != USDFromCents(300000_00) ||
				co.CumulativeFederalTax != USDFromCents(74744_25) ||
				co.CumulativeEarlyPenalty != USDFromCents(tc.wantPenaltyCents) ||
				co.CumulativeAfterTaxCashFlow != USDFromCents(tc.wantNetProceeds) ||
				co.TerminalPretaxBalance != USDFromCents(0) ||
				co.TerminalAfterTaxBequest != USDFromCents(0) ||
				co.TotalAfterTaxValue != USDFromCents(tc.wantNetProceeds) ||
				co.AfterTaxPresentValue != USDFromCents(tc.wantNetProceeds) ||
				co.AfterTaxPVAdvantageVsBest != USDFromCents(tc.wantNetProceeds-292957_63) ||
				co.FirstYearPrimaryMonthlyGross != USDFromCents(0) {
				t.Fatalf("cash-out outcome = %+v", co)
			}
			if co.CashOutDetails == nil {
				t.Fatal("cashOutDetails is nil")
			}
			d := *co.CashOutDetails
			if d.GrossLumpSum != USDFromCents(300000_00) ||
				d.IncrementalFederalTax != USDFromCents(74744_25) ||
				d.EarlyWithdrawalPenalty != USDFromCents(tc.wantPenaltyCents) ||
				d.RuleOf55Applied != tc.wantRuleOf55 ||
				d.MandatoryWithholding != USDFromCents(60000_00) ||
				d.TaxSettlementAtFiling != USDFromCents(tc.wantSettlement) ||
				d.NetAfterTaxProceeds != USDFromCents(tc.wantNetProceeds) {
				t.Fatalf("cashOutDetails = %+v, want (gross=300000.00 incTax=74744.25 pen=%d rule55=%v wh=60000.00 settle=%d net=%d)",
					d, tc.wantPenaltyCents, tc.wantRuleOf55, tc.wantSettlement, tc.wantNetProceeds)
			}

			// Baseline yearlyRows for cash-out: year 0 carries lump sum, subsequent years carry $0.00.
			if len(co.YearlyRows) != 30 {
				t.Fatalf("cash-out yearlyRows len = %d, want 30", len(co.YearlyRows))
			}
			if co.YearlyRows[0].GrossCashFlow != USDFromCents(300000_00) ||
				co.YearlyRows[0].IncrementalFederalTax != USDFromCents(74744_25) ||
				co.YearlyRows[0].EarlyWithdrawalPenalty != USDFromCents(tc.wantPenaltyCents) ||
				co.YearlyRows[0].AfterTaxCashFlow != USDFromCents(tc.wantNetProceeds) {
				t.Fatalf("cash-out year 0 row = %+v", co.YearlyRows[0])
			}
			for i := 1; i < len(co.YearlyRows); i++ {
				r := co.YearlyRows[i]
				if r.GrossCashFlow != USDFromCents(0) ||
					r.IncrementalFederalTax != USDFromCents(0) ||
					r.EarlyWithdrawalPenalty != USDFromCents(0) ||
					r.AfterTaxCashFlow != USDFromCents(0) ||
					r.CumulativeAfterTaxCashFlow != USDFromCents(tc.wantNetProceeds) {
					t.Fatalf("cash-out row[%d] = %+v", i, r)
				}
			}

			// Matrix cells omit yearlyRows on cash-out.
			if len(res.LongevityMatrix) != 1 {
				t.Fatalf("longevityMatrix len = %d, want 1", len(res.LongevityMatrix))
			}
			coMat := findPensionOption(t, res.LongevityMatrix[0], PensionOptionIDLumpSumTaxableCashOut)
			if len(coMat.YearlyRows) != 0 {
				t.Fatalf("matrix cash-out unexpectedly populated yearlyRows")
			}

			// Baseline winner (lump_sum_ira_rollover) exports Plan-ready forecastInputs.
			if res.ForecastInputs == nil ||
				res.ForecastInputs.Status != "available" ||
				res.ForecastInputs.SelectedOptionID != PensionOptionIDLumpSumIRARollover ||
				res.ForecastInputs.LumpSumRolloverIRABalance == nil ||
				*res.ForecastInputs.LumpSumRolloverIRABalance != USDFromCents(300000_00) ||
				res.ForecastInputs.GuaranteedIncome != nil ||
				len(res.ForecastInputs.Earners) != 1 ||
				len(res.ForecastInputs.LifeEvents) != 1 {
				t.Fatalf("Case C forecastInputs = %+v", res.ForecastInputs)
			}
		})
	}
}

func TestComparePensionElections_PostDeathSurvivorIRAZeroPenalty(t *testing.T) {
	// Pre-59.5 married couple where BOTH spouses remain under 59.5 throughout:
	// Primary born 1970-08-15 (age 56 in 2026) dies in 2027 (age 57).
	// Spouse born 1973-05-01 (age 53 in 2026) lives through 2031 (age 58, still < 59.5).
	// IRC §72(t): 2026-2027 (primary alive, < 59.5) -> 10% IRA penalty applies;
	// 2028-2031 (post-death survivor draws) -> 0% penalty under IRC §72(t)(2)(A)(ii).
	req := PensionElectionRequest{
		CommencementYear: 2026,
		Primary:          PensionParticipant{BirthDate: "1970-08-15", DeathAge: 57},
		Spouse:           &PensionParticipant{BirthDate: "1973-05-01", DeathAge: 58},
		Options: []PensionAnnuityOption{
			{ID: "js_100", MonthlyBenefit: USDFromCents(1500_00), SurvivorPctBps: 10000},
		},
		LumpSum:                     pensionUSDPtr(300000_00),
		IncludeTaxableCashOut:       true,
		SeparatedAtOrAfterAge55:     true,
		AnnualReturnBps:             pensionIntPtr(500),
		DiscountRateBps:             pensionIntPtr(400),
		OtherOrdinaryIncome:         pensionUSDPtr(20000_00),
		SurvivorOtherOrdinaryIncome: pensionUSDPtr(20000_00),
		IncludeYearlySchedule:       true,
	}

	res, err := ComparePensionElections(context.Background(), req)
	if err != nil {
		t.Fatalf("post-death survivor penalty test failed: %v", err)
	}
	base := *res.Baseline
	ira := findPensionOption(t, base, PensionOptionIDLumpSumIRARollover)
	if len(ira.YearlyRows) != 6 { // 2026..2031
		t.Fatalf("IRA yearlyRows len = %d, want 6", len(ira.YearlyRows))
	}

	for i, row := range ira.YearlyRows {
		if i < 2 {
			// 2026, 2027: primary alive & < 59.5 -> 10% penalty must be positive.
			if !row.PrimaryAlive {
				t.Fatalf("year %d expected primaryAlive=true", row.CalendarYear)
			}
			if row.EarlyWithdrawalPenalty.Cents() <= 0 {
				t.Fatalf("year %d expected positive 10%% IRA penalty while primary alive < 59.5, got %s",
					row.CalendarYear, row.EarlyWithdrawalPenalty)
			}
		} else {
			// 2028..2031: primary dead, surviving spouse ages 55..58 (< 59.5) -> 0% IRC §72(t)(2)(A)(ii) penalty!
			if row.PrimaryAlive || row.SpouseAlive == nil || !*row.SpouseAlive {
				t.Fatalf("year %d expected primary dead and spouse alive, got %+v", row.CalendarYear, row)
			}
			if row.GrossCashFlow.Cents() <= 0 {
				t.Fatalf("year %d expected positive survivor IRA draw, got %s", row.CalendarYear, row.GrossCashFlow)
			}
			if row.EarlyWithdrawalPenalty != USDFromCents(0) {
				t.Fatalf("year %d post-death survivor IRA draw incurred penalty %s, want $0.00 (IRC §72(t)(2)(A)(ii))",
					row.CalendarYear, row.EarlyWithdrawalPenalty)
			}
		}
	}

	// Taxable cash-out in married post-primary-death cell reports $0.00 survivor floor.
	co := findPensionOption(t, base, PensionOptionIDLumpSumTaxableCashOut)
	if co.FirstYearSurvivorMonthlyGross == nil || *co.FirstYearSurvivorMonthlyGross != USDFromCents(0) ||
		co.FirstYearSurvivorAnnualAfterTax == nil || *co.FirstYearSurvivorAnnualAfterTax != USDFromCents(0) {
		t.Fatalf("cash-out survivor floor = (%v, %v), want ($0.00, $0.00)",
			co.FirstYearSurvivorMonthlyGross, co.FirstYearSurvivorAnnualAfterTax)
	}
	if !co.CashOutDetails.RuleOf55Applied || co.CashOutDetails.EarlyWithdrawalPenalty != USDFromCents(0) {
		t.Fatalf("cash-out Rule of 55 mismatch: %+v", co.CashOutDetails)
	}
}

func TestComparePensionElections_TaxableCashOutEdgeCasesAndAge59HalfBoundary(t *testing.T) {
	t.Run("age 59.5 exact Dec 31 calendar-year boundary", func(t *testing.T) {
		// Born 1967-06-30 -> Age59AndHalf = 2026-12-30 (NOT after 2026-12-31) -> 0% penalty in 2026.
		// Born 1967-07-01 -> Age59AndHalf = 2027-01-01 (AFTER 2026-12-31) -> 10% penalty in 2026, 0% in 2027.
		makeReq := func(birth string) PensionElectionRequest {
			return PensionElectionRequest{
				CommencementYear:        2026,
				Primary:                 PensionParticipant{BirthDate: birth, DeathAge: 62},
				Options:                 []PensionAnnuityOption{{ID: "single_life", MonthlyBenefit: USDFromCents(1500_00)}},
				LumpSum:                 pensionUSDPtr(100000_00),
				IncludeTaxableCashOut:   true,
				SeparatedAtOrAfterAge55: false,
				IncludeYearlySchedule:   true,
			}
		}

		resExempt, err := ComparePensionElections(context.Background(), makeReq("1967-06-30"))
		if err != nil {
			t.Fatalf("1967-06-30 failed: %v", err)
		}
		iraExempt := findPensionOption(t, *resExempt.Baseline, PensionOptionIDLumpSumIRARollover)
		coExempt := findPensionOption(t, *resExempt.Baseline, PensionOptionIDLumpSumTaxableCashOut)
		if iraExempt.CumulativeEarlyPenalty != USDFromCents(0) || coExempt.CumulativeEarlyPenalty != USDFromCents(0) {
			t.Fatalf("1967-06-30 (59.5 on 2026-12-30) should incur $0 penalty, got ira=%s co=%s",
				iraExempt.CumulativeEarlyPenalty, coExempt.CumulativeEarlyPenalty)
		}

		resPenalized, err := ComparePensionElections(context.Background(), makeReq("1967-07-01"))
		if err != nil {
			t.Fatalf("1967-07-01 failed: %v", err)
		}
		iraPen := findPensionOption(t, *resPenalized.Baseline, PensionOptionIDLumpSumIRARollover)
		coPen := findPensionOption(t, *resPenalized.Baseline, PensionOptionIDLumpSumTaxableCashOut)
		if iraPen.YearlyRows[0].EarlyWithdrawalPenalty.Cents() <= 0 || iraPen.YearlyRows[1].EarlyWithdrawalPenalty != USDFromCents(0) {
			t.Fatalf("1967-07-01 IRA penalty should apply in 2026 only, got 2026=%s 2027=%s",
				iraPen.YearlyRows[0].EarlyWithdrawalPenalty, iraPen.YearlyRows[1].EarlyWithdrawalPenalty)
		}
		if coPen.CashOutDetails.EarlyWithdrawalPenalty != USDFromCents(10000_00) {
			t.Fatalf("1967-07-01 cash-out penalty = %s, want 10000.00", coPen.CashOutDetails.EarlyWithdrawalPenalty)
		}
	})

	t.Run("age >= 59.5 does not mark ruleOf55Applied and allows negative taxSettlementAtFiling refund", func(t *testing.T) {
		// Age 65 single filer with $50,000 lump sum and $0 other income:
		// 20% mandatory withholding ($10,000.00) exceeds incremental federal tax -> negative settlement (refund).
		req := PensionElectionRequest{
			CommencementYear:        2026,
			Primary:                 PensionParticipant{BirthDate: "1961-01-15", DeathAge: 70},
			Options:                 []PensionAnnuityOption{{ID: "single_life", MonthlyBenefit: USDFromCents(500_00)}},
			LumpSum:                 pensionUSDPtr(50000_00),
			IncludeTaxableCashOut:   true,
			SeparatedAtOrAfterAge55: true,
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("age 65 cash-out failed: %v", err)
		}
		co := findPensionOption(t, *res.Baseline, PensionOptionIDLumpSumTaxableCashOut)
		if co.CashOutDetails.RuleOf55Applied {
			t.Fatal("age >= 59.5 cash-out should have ruleOf55Applied=false")
		}
		if co.CashOutDetails.EarlyWithdrawalPenalty != USDFromCents(0) {
			t.Fatalf("age 65 cash-out penalty = %s, want 0.00", co.CashOutDetails.EarlyWithdrawalPenalty)
		}
		if co.CashOutDetails.MandatoryWithholding != USDFromCents(10000_00) {
			t.Fatalf("mandatoryWithholding = %s, want 10000.00", co.CashOutDetails.MandatoryWithholding)
		}
		if co.CashOutDetails.TaxSettlementAtFiling.Cents() >= 0 {
			t.Fatalf("expected negative taxSettlementAtFiling (refund), got %s", co.CashOutDetails.TaxSettlementAtFiling)
		}
		wantSettle := co.CashOutDetails.IncrementalFederalTax.Cents() - co.CashOutDetails.MandatoryWithholding.Cents()
		if co.CashOutDetails.TaxSettlementAtFiling.Cents() != wantSettle {
			t.Fatalf("taxSettlementAtFiling = %d, want %d", co.CashOutDetails.TaxSettlementAtFiling.Cents(), wantSettle)
		}
	})

	t.Run("exact PV tie prefers lump_sum_ira_rollover over lump_sum_taxable_cashout", func(t *testing.T) {
		// 1-year horizon, 0% return, 0% discount, 0% terminal tax, and $0 other income
		// (below standard deduction -> $0 federal tax on $10,000).
		// IRA draws $6,000 + $4,000 terminal balance = $10,000 PV; cash-out nets $10,000 PV;
		// annuity nets $6,000 PV. Exact PV tie between IRA and cash-out -> IRA must win.
		req := PensionElectionRequest{
			CommencementYear:         2026,
			Primary:                  PensionParticipant{BirthDate: "1961-01-15", DeathAge: 65},
			Options:                  []PensionAnnuityOption{{ID: "single_life", MonthlyBenefit: USDFromCents(500_00)}},
			LumpSum:                  pensionUSDPtr(10000_00),
			IncludeTaxableCashOut:    true,
			AnnualReturnBps:          pensionIntPtr(0),
			DiscountRateBps:          pensionIntPtr(0),
			TerminalPretaxTaxRateBps: pensionIntPtr(0),
			OtherOrdinaryIncome:      pensionUSDPtr(0),
		}
		res, err := ComparePensionElections(context.Background(), req)
		if err != nil {
			t.Fatalf("IRA vs cashout tie-break failed: %v", err)
		}
		ira := findPensionOption(t, *res.Baseline, PensionOptionIDLumpSumIRARollover)
		co := findPensionOption(t, *res.Baseline, PensionOptionIDLumpSumTaxableCashOut)
		if ira.AfterTaxPresentValue != USDFromCents(10000_00) || co.AfterTaxPresentValue != USDFromCents(10000_00) {
			t.Fatalf("expected exact $10,000.00 PV tie, got ira=%s co=%s", ira.AfterTaxPresentValue, co.AfterTaxPresentValue)
		}
		if res.Baseline.BestOptionID != PensionOptionIDLumpSumIRARollover {
			t.Fatalf("bestOptionId = %q, want lump_sum_ira_rollover on exact tie with lump_sum_taxable_cashout", res.Baseline.BestOptionID)
		}
	})
}
