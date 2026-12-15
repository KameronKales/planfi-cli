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
