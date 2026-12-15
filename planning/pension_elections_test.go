package planning

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

func pensionIntPtr(v int) *int { return &v }

func pensionUSDPtr(cents int64) *USD {
	u := USDFromCents(cents)
	return &u
}

func findPensionOption(t *testing.T, cell PensionLongevityCell, id string) PensionOptionOutcome {
	t.Helper()
	for _, opt := range cell.Options {
		if opt.OptionID == id {
			return opt
		}
	}
	t.Fatalf("option %q not found in cell (%d, %v)", id, cell.PrimaryDeathAge, cell.SpouseDeathAge)
	return PensionOptionOutcome{}
}

func TestComparePensionElections_CaseA_AnnuityMatrixAndInvariantEPV(t *testing.T) {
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
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete", res.Status)
	}
	if len(res.UnsupportedElections) != 0 {
		t.Fatalf("unsupportedElections len = %d, want 0", len(res.UnsupportedElections))
	}

	// RuleSummary assertions.
	if res.RuleSummary == nil {
		t.Fatal("ruleSummary is nil")
	}
	if res.RuleSummary.CommencementYear != 2026 ||
		res.RuleSummary.PrimaryCommencementAge != 65 ||
		res.RuleSummary.SpouseCommencementAge == nil || *res.RuleSummary.SpouseCommencementAge != 63 ||
		res.RuleSummary.InitialFilingStatus != "married_joint" ||
		res.RuleSummary.PrimaryRMDStartAge != 75 ||
		res.RuleSummary.SpouseRMDStartAge == nil || *res.RuleSummary.SpouseRMDStartAge != 75 ||
		res.RuleSummary.BenchmarkOptionID != "single_life" {
		t.Fatalf("unexpected ruleSummary: %+v", res.RuleSummary)
	}

	// All 5 exclusions must always be emitted on complete results.
	wantExclusions := []string{
		"state_tax",
		"itemized_deductions",
		"social_security_and_irmaa_interaction",
		"unisex_independent_mortality",
		"credit_and_pbgc_risk",
	}
	if len(res.Exclusions) != len(wantExclusions) {
		t.Fatalf("exclusions len = %d, want %d", len(res.Exclusions), len(wantExclusions))
	}
	for i, code := range wantExclusions {
		if res.Exclusions[i].Code != code || res.Exclusions[i].Message == "" {
			t.Fatalf("exclusions[%d] = %+v, want code %q with non-empty message", i, res.Exclusions[i], code)
		}
	}

	// Exact-rational IRS Table 4 Actuarial EPV & money's worth bps.
	wantActuarial := []struct {
		id  string
		epv int64
		mw  int
	}{
		{"single_life", 400945_61, 10024},
		{"js_50", 383450_97, 9586},
		{"js_100", 376448_39, 9411},
	}
	if len(res.ActuarialSummary) != len(wantActuarial) {
		t.Fatalf("actuarialSummary len = %d, want %d", len(res.ActuarialSummary), len(wantActuarial))
	}
	for i, w := range wantActuarial {
		got := res.ActuarialSummary[i]
		if got.OptionID != w.id || got.PreTaxActuarialEPV.Cents() != w.epv || got.ActuarialMoneysWorthBps == nil || *got.ActuarialMoneysWorthBps != w.mw {
			t.Fatalf("actuarialSummary[%d] = %+v, want id=%s epv=%d mw=%d", i, got, w.id, w.epv, w.mw)
		}
	}

	// Verify ActuarialSummary is strictly invariant across different longevity pairs.
	reqAltLongevity := req
	reqAltLongevity.Primary.DeathAge = 72
	reqAltLongevity.Spouse = &PensionParticipant{BirthDate: "1963-06-10", DeathAge: 72}
	reqAltLongevity.LongevityPairs = nil
	resAlt, err := ComparePensionElections(context.Background(), reqAltLongevity)
	if err != nil {
		t.Fatalf("ComparePensionElections alt longevity failed: %v", err)
	}
	for i, w := range wantActuarial {
		got := resAlt.ActuarialSummary[i]
		if got.PreTaxActuarialEPV.Cents() != w.epv || *got.ActuarialMoneysWorthBps != w.mw {
			t.Fatalf("actuarialSummary not invariant across longevity pairs: got %+v, want epv=%d mw=%d", got, w.epv, w.mw)
		}
	}

	// Baseline cell (85, 93) checks.
	if res.Baseline == nil {
		t.Fatal("baseline is nil")
	}
	base := *res.Baseline
	if base.PrimaryDeathYear != 2046 || base.SpouseDeathYear == nil || *base.SpouseDeathYear != 2056 ||
		base.FinalCalendarYear != 2056 || base.WidowTaxTransitionYear == nil || *base.WidowTaxTransitionYear != 2047 {
		t.Fatalf("unexpected baseline dates: %+v", base)
	}
	if base.BestOptionID != PensionOptionIDLumpSumIRARollover || base.BestAfterTaxPresentValue != USDFromCents(392460_18) {
		t.Fatalf("baseline best = (%q, %s), want (lump_sum_ira_rollover, 392460.18)", base.BestOptionID, base.BestAfterTaxPresentValue)
	}

	sl := findPensionOption(t, base, "single_life")
	if sl.CumulativeAfterTaxCashFlow != USDFromCents(536964_00) ||
		sl.AfterTaxPresentValue != USDFromCents(358822_49) ||
		sl.AfterTaxPVAdvantageVsBest != USDFromCents(358822_49-392460_18) ||
		sl.FirstYearPrimaryMonthlyGross != USDFromCents(2400_00) ||
		sl.FirstYearSurvivorMonthlyGross == nil || *sl.FirstYearSurvivorMonthlyGross != USDFromCents(0) ||
		sl.FirstYearSurvivorAnnualAfterTax == nil || *sl.FirstYearSurvivorAnnualAfterTax != USDFromCents(0) ||
		sl.BreakEvenVsSingleLife != nil {
		t.Fatalf("unexpected single_life outcome: %+v", sl)
	}
	if len(sl.YearlyRows) != 31 { // 2026..2056 inclusive
		t.Fatalf("baseline single_life yearlyRows len = %d, want 31", len(sl.YearlyRows))
	}

	j50 := findPensionOption(t, base, "js_50")
	if j50.CumulativeAfterTaxCashFlow != USDFromCents(581316_00) ||
		j50.AfterTaxPresentValue != USDFromCents(353844_00) ||
		j50.AfterTaxPVAdvantageVsBest != USDFromCents(353844_00-392460_18) ||
		j50.FirstYearSurvivorMonthlyGross == nil || *j50.FirstYearSurvivorMonthlyGross != USDFromCents(1050_00) ||
		j50.FirstYearSurvivorAnnualAfterTax == nil || *j50.FirstYearSurvivorAnnualAfterTax != USDFromCents(11088_00) {
		t.Fatalf("unexpected js_50 outcome: %+v", j50)
	}
	if j50.BreakEvenVsSingleLife == nil ||
		j50.BreakEvenVsSingleLife.ReferenceOptionID != "single_life" ||
		j50.BreakEvenVsSingleLife.CalendarYear == nil || *j50.BreakEvenVsSingleLife.CalendarYear != 2052 ||
		j50.BreakEvenVsSingleLife.SurvivorAge == nil || *j50.BreakEvenVsSingleLife.SurvivorAge != 89 {
		t.Fatalf("unexpected js_50 breakEvenVsSingleLife: %+v", j50.BreakEvenVsSingleLife)
	}

	j100 := findPensionOption(t, base, "js_100")
	if j100.CumulativeAfterTaxCashFlow != USDFromCents(626724_00) ||
		j100.AfterTaxPresentValue != USDFromCents(356162_99) ||
		j100.FirstYearSurvivorMonthlyGross == nil || *j100.FirstYearSurvivorMonthlyGross != USDFromCents(1900_00) ||
		j100.FirstYearSurvivorAnnualAfterTax == nil || *j100.FirstYearSurvivorAnnualAfterTax != USDFromCents(20064_00) {
		t.Fatalf("unexpected js_100 outcome: %+v", j100)
	}
	if j100.BreakEvenVsSingleLife == nil ||
		j100.BreakEvenVsSingleLife.ReferenceOptionID != "single_life" ||
		j100.BreakEvenVsSingleLife.CalendarYear == nil || *j100.BreakEvenVsSingleLife.CalendarYear != 2052 ||
		j100.BreakEvenVsSingleLife.SurvivorAge == nil || *j100.BreakEvenVsSingleLife.SurvivorAge != 89 {
		t.Fatalf("unexpected js_100 breakEvenVsSingleLife: %+v", j100.BreakEvenVsSingleLife)
	}

	// Matrix cells omit yearlyRows even when includeYearlySchedule == true.
	if len(res.LongevityMatrix) != 3 {
		t.Fatalf("longevityMatrix len = %d, want 3", len(res.LongevityMatrix))
	}
	for ci, cell := range res.LongevityMatrix {
		for _, opt := range cell.Options {
			if len(opt.YearlyRows) != 0 {
				t.Fatalf("longevityMatrix[%d] option %q unexpectedly populated yearlyRows", ci, opt.OptionID)
			}
		}
	}

	// Cell (72, 72): J&S never overtakes single_life -> breakEvenVsSingleLife emits null fields.
	cell72 := res.LongevityMatrix[1]
	j50_72 := findPensionOption(t, cell72, "js_50")
	if j50_72.BreakEvenVsSingleLife == nil ||
		j50_72.BreakEvenVsSingleLife.ReferenceOptionID != "single_life" ||
		j50_72.BreakEvenVsSingleLife.CalendarYear != nil ||
		j50_72.BreakEvenVsSingleLife.SurvivorAge != nil {
		t.Fatalf("cell (72,72) js_50 breakEvenVsSingleLife = %+v, want {single_life, nil, nil}", j50_72.BreakEvenVsSingleLife)
	}
	rawBE, err := json.Marshal(j50_72.BreakEvenVsSingleLife)
	if err != nil {
		t.Fatalf("marshal breakEvenVsSingleLife: %v", err)
	}
	const wantNullBE = `{"referenceOptionId":"single_life","calendarYear":null,"survivorAge":null}`
	if string(rawBE) != wantNullBE {
		t.Fatalf("breakEvenVsSingleLife JSON = %s, want %s", rawBE, wantNullBE)
	}

	// Cell (95, 95): single_life PV = $449,763.46.
	cell95 := res.LongevityMatrix[2]
	sl95 := findPensionOption(t, cell95, "single_life")
	if sl95.AfterTaxPresentValue != USDFromCents(449763_46) {
		t.Fatalf("cell (95,95) single_life PV = %s, want 449763.46", sl95.AfterTaxPresentValue)
	}
}

func TestComparePensionElections_CaseB_WidowTaxAndOBBBABoundary(t *testing.T) {
	makeReq := func(primaryDeathAge int) PensionElectionRequest {
		return PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: primaryDeathAge},
			Spouse:           &PensionParticipant{BirthDate: "1961-06-15", DeathAge: 69},
			Options: []PensionAnnuityOption{
				{ID: "js_100", MonthlyBenefit: USDFromCents(2500_00), SurvivorPctBps: 10000, ColaBps: 0},
			},
			DiscountRateBps:             pensionIntPtr(400),
			InflationBps:                pensionIntPtr(0),
			OtherOrdinaryIncome:         pensionUSDPtr(60000_00),
			SurvivorOtherOrdinaryIncome: pensionUSDPtr(60000_00),
			IncludeYearlySchedule:       true,
		}
	}

	// Primary dies 2028 (age 67): IRC §6013(a)(3) preserves MFJ in 2028; 2029-2030 Single + OBBBA sunset.
	res2028, err := ComparePensionElections(context.Background(), makeReq(67))
	if err != nil {
		t.Fatalf("Case B (2028 death) failed: %v", err)
	}
	if res2028.Baseline.WidowTaxTransitionYear == nil || *res2028.Baseline.WidowTaxTransitionYear != 2029 {
		t.Fatalf("Case B (2028 death) widowTaxTransitionYear = %v, want 2029", res2028.Baseline.WidowTaxTransitionYear)
	}
	opt2028 := res2028.Baseline.Options[0]
	if opt2028.CumulativeFederalTax != USDFromCents(21552_00) ||
		opt2028.CumulativeAfterTaxCashFlow != USDFromCents(128448_00) ||
		opt2028.AfterTaxPresentValue != USDFromCents(114614_19) {
		t.Fatalf("Case B (2028 death) totals = (tax=%s net=%s pv=%s), want (21552.00, 128448.00, 114614.19)",
			opt2028.CumulativeFederalTax, opt2028.CumulativeAfterTaxCashFlow, opt2028.AfterTaxPresentValue)
	}
	if len(opt2028.YearlyRows) != 5 {
		t.Fatalf("Case B (2028 death) yearlyRows len = %d, want 5", len(opt2028.YearlyRows))
	}
	// 2026..2028 MFJ ($3,354 tax / $26,646 net); 2029..2030 Single ($5,745 tax / $24,255 net).
	for i := 0; i < 3; i++ {
		row := opt2028.YearlyRows[i]
		if row.FilingStatus != "married_joint" || row.EligibleSeniors != 2 ||
			row.IncrementalFederalTax != USDFromCents(3354_00) || row.AfterTaxCashFlow != USDFromCents(26646_00) {
			t.Fatalf("Case B (2028 death) row[%d] (%d) = %+v", i, row.CalendarYear, row)
		}
	}
	for i := 3; i < 5; i++ {
		row := opt2028.YearlyRows[i]
		if row.FilingStatus != "single" || row.EligibleSeniors != 1 ||
			row.IncrementalFederalTax != USDFromCents(5745_00) || row.AfterTaxCashFlow != USDFromCents(24255_00) {
			t.Fatalf("Case B (2028 death) row[%d] (%d) = %+v", i, row.CalendarYear, row)
		}
	}

	// Adjacent control: Primary dies 2027 (age 66) -> 2028 transitions to Single WITH OBBBA active
	// ($90k MAGI hits 6% phase-out above $75k -> $23,250 ded -> $5,343 tax, +$1,989.00 widow's tax jump).
	res2027, err := ComparePensionElections(context.Background(), makeReq(66))
	if err != nil {
		t.Fatalf("Case B (2027 control) failed: %v", err)
	}
	if res2027.Baseline.WidowTaxTransitionYear == nil || *res2027.Baseline.WidowTaxTransitionYear != 2028 {
		t.Fatalf("Case B (2027 control) widowTaxTransitionYear = %v, want 2028", res2027.Baseline.WidowTaxTransitionYear)
	}
	opt2027 := res2027.Baseline.Options[0]
	if opt2027.CumulativeFederalTax != USDFromCents(23541_00) ||
		opt2027.CumulativeAfterTaxCashFlow != USDFromCents(126459_00) ||
		opt2027.AfterTaxPresentValue != USDFromCents(112845_98) {
		t.Fatalf("Case B (2027 control) totals = (tax=%s net=%s pv=%s), want (23541.00, 126459.00, 112845.98)",
			opt2027.CumulativeFederalTax, opt2027.CumulativeAfterTaxCashFlow, opt2027.AfterTaxPresentValue)
	}
	row2028Control := opt2027.YearlyRows[2]
	if row2028Control.CalendarYear != 2028 || row2028Control.FilingStatus != "single" ||
		row2028Control.IncrementalFederalTax != USDFromCents(5343_00) ||
		row2028Control.AfterTaxCashFlow != USDFromCents(24657_00) {
		t.Fatalf("Case B (2027 control) 2028 row = %+v", row2028Control)
	}
	jump := row2028Control.IncrementalFederalTax.Cents() - opt2028.YearlyRows[2].IncrementalFederalTax.Cents()
	if jump != 1989_00 {
		t.Fatalf("2028 widow's tax jump = %d cents, want 198900 (+$1,989.00)", jump)
	}
}

func TestComparePensionElections_CaseD_COLAAndNonRoundCents(t *testing.T) {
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
	}

	res, err := ComparePensionElections(context.Background(), req)
	if err != nil {
		t.Fatalf("Case D failed: %v", err)
	}
	if res.RuleSummary.PrimaryRMDStartAge != 73 ||
		res.RuleSummary.SpouseRMDStartAge == nil || *res.RuleSummary.SpouseRMDStartAge != 75 {
		t.Fatalf("Case D RMD start ages = (%d, %v), want (73, 75)", res.RuleSummary.PrimaryRMDStartAge, res.RuleSummary.SpouseRMDStartAge)
	}

	// Table 4 EPV checks.
	if res.ActuarialSummary[0].PreTaxActuarialEPV != USDFromCents(312326_27) {
		t.Fatalf("Case D level_js50 EPV = %s, want 312326.27", res.ActuarialSummary[0].PreTaxActuarialEPV)
	}
	if res.ActuarialSummary[1].PreTaxActuarialEPV != USDFromCents(339288_41) {
		t.Fatalf("Case D cola_js50 EPV = %s, want 339288.41", res.ActuarialSummary[1].PreTaxActuarialEPV)
	}

	base := *res.Baseline
	if base.BestOptionID != "cola_js50" || base.BestAfterTaxPresentValue != USDFromCents(280878_33) {
		t.Fatalf("Case D winner = (%q, %s), want (cola_js50, 280878.33)", base.BestOptionID, base.BestAfterTaxPresentValue)
	}

	lvl := findPensionOption(t, base, "level_js50")
	if lvl.CumulativePreTaxCashFlow != USDFromCents(461267_22) ||
		lvl.CumulativeAfterTaxCashFlow != USDFromCents(412858_23) ||
		lvl.AfterTaxPresentValue != USDFromCents(268643_14) ||
		lvl.AfterTaxPVAdvantageVsBest != USDFromCents(-12235_19) ||
		lvl.FirstYearSurvivorMonthlyGross == nil || *lvl.FirstYearSurvivorMonthlyGross != USDFromCents(937_54) ||
		lvl.FirstYearSurvivorAnnualAfterTax == nil || *lvl.FirstYearSurvivorAnnualAfterTax != USDFromCents(10011_37) {
		t.Fatalf("Case D level_js50 outcome = %+v", lvl)
	}

	cola := findPensionOption(t, base, "cola_js50")
	if cola.CumulativePreTaxCashFlow != USDFromCents(511525_36) ||
		cola.CumulativeAfterTaxCashFlow != USDFromCents(456879_50) ||
		cola.AfterTaxPresentValue != USDFromCents(280878_33) ||
		cola.AfterTaxPVAdvantageVsBest != USDFromCents(0) ||
		cola.FirstYearSurvivorMonthlyGross == nil || *cola.FirstYearSurvivorMonthlyGross != USDFromCents(1068_39) ||
		cola.FirstYearSurvivorAnnualAfterTax == nil || *cola.FirstYearSurvivorAnnualAfterTax != USDFromCents(11393_24) {
		t.Fatalf("Case D cola_js50 outcome = %+v", cola)
	}
}

func TestComparePensionElections_CaseE_Table4SingleLifeParity(t *testing.T) {
	req := PensionElectionRequest{
		CommencementYear: 2026,
		Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 85},
		Options: []PensionAnnuityOption{
			{ID: "single_life", MonthlyBenefit: USDFromCents(2400_00), SurvivorPctBps: 0, ColaBps: 0},
		},
		DiscountRateBps: pensionIntPtr(400),
	}
	res, err := ComparePensionElections(context.Background(), req)
	if err != nil {
		t.Fatalf("Case E failed: %v", err)
	}
	if res.RuleSummary.InitialFilingStatus != "single" ||
		res.RuleSummary.SpouseCommencementAge != nil ||
		res.RuleSummary.SpouseRMDStartAge != nil {
		t.Fatalf("Case E ruleSummary = %+v", res.RuleSummary)
	}
	if len(res.ActuarialSummary) != 1 ||
		res.ActuarialSummary[0].PreTaxActuarialEPV != USDFromCents(400945_61) ||
		res.ActuarialSummary[0].ActuarialMoneysWorthBps != nil {
		t.Fatalf("Case E actuarialSummary = %+v, want EPV 400945.61 and nil moneysWorth", res.ActuarialSummary)
	}
	opt := res.Baseline.Options[0]
	if opt.FirstYearSurvivorMonthlyGross != nil || opt.FirstYearSurvivorAnnualAfterTax != nil || res.Baseline.WidowTaxTransitionYear != nil {
		t.Fatalf("single filer should omit survivor fields, got %+v", opt)
	}
}

func TestComparePensionElections_CaseF_SpecialCircumstancesAndValidation(t *testing.T) {
	allSpecialCodes := []string{
		"period_certain_guarantee",
		"pop_up_provision",
		"non_spousal_beneficiary",
		"after_tax_pension_basis",
		"sepp_72t_schedule",
		"pbgc_guarantee_cap",
		"qdro_benefit_split",
		"qualifying_surviving_spouse",
		"segment_rate_417e_recalculation",
	}

	// F1: Single special circumstance ("pop_up_provision") + JSON omission verification.
	reqF1 := PensionElectionRequest{
		CommencementYear: 2026,
		Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 85},
		Options: []PensionAnnuityOption{
			{ID: "single_life", MonthlyBenefit: USDFromCents(2400_00)},
		},
		SpecialCircumstances: []string{"pop_up_provision"},
	}
	resF1, err := ComparePensionElections(context.Background(), reqF1)
	if err != nil {
		t.Fatalf("Case F1 failed unexpectedly: %v", err)
	}
	if resF1.Status != "unsupported" {
		t.Fatalf("Case F1 status = %q, want unsupported", resF1.Status)
	}
	if resF1.LongevityMatrix == nil || len(resF1.LongevityMatrix) != 0 {
		t.Fatalf("Case F1 longevityMatrix = %#v, want non-nil empty slice", resF1.LongevityMatrix)
	}
	if len(resF1.UnsupportedElections) != 1 ||
		resF1.UnsupportedElections[0].Code != "pop_up_provision" ||
		resF1.UnsupportedElections[0].Pointer != "/specialCircumstances/0" ||
		resF1.UnsupportedElections[0].Message == "" {
		t.Fatalf("Case F1 unsupportedElections = %+v", resF1.UnsupportedElections)
	}

	// Verify wire JSON omits all complete-only fields and emits empty longevityMatrix.
	rawF1, err := json.Marshal(resF1)
	if err != nil {
		t.Fatalf("marshal F1: %v", err)
	}
	var objF1 map[string]json.RawMessage
	if err := json.Unmarshal(rawF1, &objF1); err != nil {
		t.Fatalf("unmarshal F1 raw: %v", err)
	}
	for _, omitted := range []string{"ruleSummary", "actuarialSummary", "baseline", "forecastInputs", "assumptions", "exclusions"} {
		if _, exists := objF1[omitted]; exists {
			t.Fatalf("unsupported response must omit %q, got %s", omitted, rawF1)
		}
	}
	if string(objF1["longevityMatrix"]) != "[]" {
		t.Fatalf("unsupported longevityMatrix JSON = %s, want []", objF1["longevityMatrix"])
	}

	// All 9 specialCircumstances individually and together produce exact pointers.
	reqAll := reqF1
	reqAll.SpecialCircumstances = slices.Clone(allSpecialCodes)
	resAll, err := ComparePensionElections(context.Background(), reqAll)
	if err != nil {
		t.Fatalf("all 9 specialCircumstances failed: %v", err)
	}
	if resAll.Status != "unsupported" || len(resAll.UnsupportedElections) != 9 {
		t.Fatalf("all 9 specialCircumstances status=%q len=%d", resAll.Status, len(resAll.UnsupportedElections))
	}
	for i, code := range allSpecialCodes {
		wantPtr := "/specialCircumstances/" + string(rune('0'+i))
		got := resAll.UnsupportedElections[i]
		if got.Code != code || got.Pointer != wantPtr || got.Message == "" {
			t.Fatalf("unsupported[%d] = %+v, want code=%s ptr=%s", i, got, code, wantPtr)
		}
	}

	// F2, F3, and full validation pointer coverage.
	baseReq := func() PensionElectionRequest {
		return PensionElectionRequest{
			CommencementYear: 2026,
			Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 85},
			Spouse:           &PensionParticipant{BirthDate: "1963-06-10", DeathAge: 90},
			Options: []PensionAnnuityOption{
				{ID: "single_life", MonthlyBenefit: USDFromCents(2400_00)},
			},
		}
	}

	validationCases := []struct {
		name    string
		mutate  func(*PensionElectionRequest)
		wantPtr string
	}{
		{
			name: "F2 survivorPctBps > 0 without spouse",
			mutate: func(r *PensionElectionRequest) {
				r.Spouse = nil
				r.Options[0].SurvivorPctBps = 5000
			},
			wantPtr: "/options/0/survivorPctBps",
		},
		{
			name: "F3 includeTaxableCashOut without lumpSum",
			mutate: func(r *PensionElectionRequest) {
				r.LumpSum = nil
				r.IncludeTaxableCashOut = true
			},
			wantPtr: "/includeTaxableCashOut",
		},
		{
			name:    "commencementYear below 2026",
			mutate:  func(r *PensionElectionRequest) { r.CommencementYear = 2025 },
			wantPtr: "/commencementYear",
		},
		{
			name:    "commencementYear above 2100",
			mutate:  func(r *PensionElectionRequest) { r.CommencementYear = 2101 },
			wantPtr: "/commencementYear",
		},
		{
			name:    "primary invalid birthDate",
			mutate:  func(r *PensionElectionRequest) { r.Primary.BirthDate = "1961-02-29" },
			wantPtr: "/primary/birthDate",
		},
		{
			name:    "primary too young",
			mutate:  func(r *PensionElectionRequest) { r.Primary.BirthDate = "1990-01-01" },
			wantPtr: "/primary/birthDate",
		},
		{
			name:    "primary deathAge below commencement age",
			mutate:  func(r *PensionElectionRequest) { r.Primary.DeathAge = 64 },
			wantPtr: "/primary/deathAge",
		},
		{
			name:    "spouse too young",
			mutate:  func(r *PensionElectionRequest) { r.Spouse.BirthDate = "2010-01-01" },
			wantPtr: "/spouse/birthDate",
		},
		{
			name:    "spouse deathAge above 120",
			mutate:  func(r *PensionElectionRequest) { r.Spouse.DeathAge = 121 },
			wantPtr: "/spouse/deathAge",
		},
		{
			name:    "empty options",
			mutate:  func(r *PensionElectionRequest) { r.Options = nil },
			wantPtr: "/options",
		},
		{
			name: "more than 8 options",
			mutate: func(r *PensionElectionRequest) {
				r.Options = make([]PensionAnnuityOption, 9)
				for i := range r.Options {
					r.Options[i] = PensionAnnuityOption{ID: "opt_" + string(rune('a'+i)), MonthlyBenefit: USDFromCents(1000_00)}
				}
			},
			wantPtr: "/options",
		},
		{
			name:    "reserved option id lump_sum_ira_rollover",
			mutate:  func(r *PensionElectionRequest) { r.Options[0].ID = PensionOptionIDLumpSumIRARollover },
			wantPtr: "/options/0/id",
		},
		{
			name:    "reserved option id lump_sum_taxable_cashout",
			mutate:  func(r *PensionElectionRequest) { r.Options[0].ID = PensionOptionIDLumpSumTaxableCashOut },
			wantPtr: "/options/0/id",
		},
		{
			name: "duplicate option id",
			mutate: func(r *PensionElectionRequest) {
				r.Options = append(r.Options, PensionAnnuityOption{ID: "single_life", MonthlyBenefit: USDFromCents(2000_00)})
			},
			wantPtr: "/options/1/id",
		},
		{
			name:    "option id with whitespace",
			mutate:  func(r *PensionElectionRequest) { r.Options[0].ID = " single_life" },
			wantPtr: "/options/0/id",
		},
		{
			name:    "option zero monthlyBenefit",
			mutate:  func(r *PensionElectionRequest) { r.Options[0].MonthlyBenefit = USDFromCents(0) },
			wantPtr: "/options/0/monthlyBenefit",
		},
		{
			name:    "option survivorPctBps above 10000",
			mutate:  func(r *PensionElectionRequest) { r.Options[0].SurvivorPctBps = 10001 },
			wantPtr: "/options/0/survivorPctBps",
		},
		{
			name:    "option colaBps above 1000",
			mutate:  func(r *PensionElectionRequest) { r.Options[0].ColaBps = 1001 },
			wantPtr: "/options/0/colaBps",
		},
		{
			name:    "lumpSum zero",
			mutate:  func(r *PensionElectionRequest) { r.LumpSum = pensionUSDPtr(0) },
			wantPtr: "/lumpSum",
		},
		{
			name:    "unknown benchmarkOptionId",
			mutate:  func(r *PensionElectionRequest) { r.BenchmarkOptionID = "nonexistent" },
			wantPtr: "/benchmarkOptionId",
		},
		{
			name: "longevityPairs missing spouseDeathAge when married",
			mutate: func(r *PensionElectionRequest) {
				r.LongevityPairs = []PensionLongevityPair{{PrimaryDeathAge: 85}}
			},
			wantPtr: "/longevityPairs/0/spouseDeathAge",
		},
		{
			name: "longevityPairs has spouseDeathAge when single",
			mutate: func(r *PensionElectionRequest) {
				r.Spouse = nil
				r.LongevityPairs = []PensionLongevityPair{{PrimaryDeathAge: 85, SpouseDeathAge: pensionIntPtr(85)}}
			},
			wantPtr: "/longevityPairs/0/spouseDeathAge",
		},
		{
			name: "duplicate longevity pair",
			mutate: func(r *PensionElectionRequest) {
				r.LongevityPairs = []PensionLongevityPair{
					{PrimaryDeathAge: 85, SpouseDeathAge: pensionIntPtr(90)},
					{PrimaryDeathAge: 85, SpouseDeathAge: pensionIntPtr(90)},
				}
			},
			wantPtr: "/longevityPairs/1",
		},
		{
			name:    "annualReturnBps out of range",
			mutate:  func(r *PensionElectionRequest) { r.AnnualReturnBps = pensionIntPtr(2001) },
			wantPtr: "/annualReturnBps",
		},
		{
			name:    "discountRateBps negative",
			mutate:  func(r *PensionElectionRequest) { r.DiscountRateBps = pensionIntPtr(-1) },
			wantPtr: "/discountRateBps",
		},
		{
			name:    "inflationBps out of range",
			mutate:  func(r *PensionElectionRequest) { r.InflationBps = pensionIntPtr(1001) },
			wantPtr: "/inflationBps",
		},
		{
			name:    "terminalPretaxTaxRateBps out of range",
			mutate:  func(r *PensionElectionRequest) { r.TerminalPretaxTaxRateBps = pensionIntPtr(5001) },
			wantPtr: "/terminalPretaxTaxRateBps",
		},
		{
			name:    "negative otherOrdinaryIncome",
			mutate:  func(r *PensionElectionRequest) { r.OtherOrdinaryIncome = pensionUSDPtr(-1) },
			wantPtr: "/otherOrdinaryIncome",
		},
		{
			name: "survivorOtherOrdinaryIncome without spouse",
			mutate: func(r *PensionElectionRequest) {
				r.Spouse = nil
				r.SurvivorOtherOrdinaryIncome = pensionUSDPtr(1000_00)
			},
			wantPtr: "/survivorOtherOrdinaryIncome",
		},
		{
			name:    "unknown specialCircumstances code",
			mutate:  func(r *PensionElectionRequest) { r.SpecialCircumstances = []string{"not_a_real_code"} },
			wantPtr: "/specialCircumstances/0",
		},
		{
			name: "duplicate specialCircumstances code",
			mutate: func(r *PensionElectionRequest) {
				r.SpecialCircumstances = []string{"pop_up_provision", "pop_up_provision"}
			},
			wantPtr: "/specialCircumstances/1",
		},
	}

	for _, tc := range validationCases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseReq()
			tc.mutate(&req)
			_, err := ComparePensionElections(context.Background(), req)
			if err == nil {
				t.Fatalf("expected error at %q, got nil", tc.wantPtr)
			}
			if !errors.Is(err, contractjson.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			gotPtr, ok := contractjson.Pointer(err)
			if !ok || gotPtr != tc.wantPtr {
				t.Fatalf("error pointer = (%q, %v), want %q (err=%v)", gotPtr, ok, tc.wantPtr, err)
			}
		})
	}
}

func TestComparePensionElections_StrictJSONDecoding(t *testing.T) {
	jsonCases := []struct {
		name    string
		payload string
		wantPtr string
	}{
		{
			name:    "unknown top-level key",
			payload: `{"commencementYear":2026,"primary":{"birthDate":"1961-01-15","deathAge":85},"options":[{"id":"sl","monthlyBenefit":{"currency":"USD","amount":"2400.00"}}],"extraField":1}`,
			wantPtr: "/extraField",
		},
		{
			name:    "duplicate key",
			payload: `{"commencementYear":2026,"commencementYear":2026,"primary":{"birthDate":"1961-01-15","deathAge":85},"options":[{"id":"sl","monthlyBenefit":{"currency":"USD","amount":"2400.00"}}]}`,
			wantPtr: "/commencementYear",
		},
		{
			name:    "null optional field",
			payload: `{"commencementYear":2026,"primary":{"birthDate":"1961-01-15","deathAge":85},"spouse":null,"options":[{"id":"sl","monthlyBenefit":{"currency":"USD","amount":"2400.00"}}]}`,
			wantPtr: "/spouse",
		},
		{
			name:    "blank benchmarkOptionId",
			payload: `{"commencementYear":2026,"primary":{"birthDate":"1961-01-15","deathAge":85},"options":[{"id":"sl","monthlyBenefit":{"currency":"USD","amount":"2400.00"}}],"benchmarkOptionId":"  "}`,
			wantPtr: "/benchmarkOptionId",
		},
		{
			name:    "blank option label",
			payload: `{"commencementYear":2026,"primary":{"birthDate":"1961-01-15","deathAge":85},"options":[{"id":"sl","label":" ","monthlyBenefit":{"currency":"USD","amount":"2400.00"}}]}`,
			wantPtr: "/options/0/label",
		},
		{
			name:    "empty longevityPairs array",
			payload: `{"commencementYear":2026,"primary":{"birthDate":"1961-01-15","deathAge":85},"options":[{"id":"sl","monthlyBenefit":{"currency":"USD","amount":"2400.00"}}],"longevityPairs":[]}`,
			wantPtr: "/longevityPairs",
		},
	}

	for _, tc := range jsonCases {
		t.Run(tc.name, func(t *testing.T) {
			var req PensionElectionRequest
			err := json.Unmarshal([]byte(tc.payload), &req)
			if err == nil {
				t.Fatalf("expected UnmarshalJSON error at %q, got nil", tc.wantPtr)
			}
			gotPtr, ok := contractjson.Pointer(err)
			if !ok || gotPtr != tc.wantPtr {
				t.Fatalf("error pointer = (%q, %v), want %q (err=%v)", gotPtr, ok, tc.wantPtr, err)
			}
		})
	}
}

func TestComparePensionElections_TieBreakAndSpouseDiesFirst(t *testing.T) {
	// Spouse dies in 2030 (age 67), primary dies in 2035 (age 74).
	// Two options with identical monthly benefit & PV -> lower survivorPctBps wins tie-break.
	req := PensionElectionRequest{
		CommencementYear: 2026,
		Primary:          PensionParticipant{BirthDate: "1961-01-15", DeathAge: 74},
		Spouse:           &PensionParticipant{BirthDate: "1963-06-10", DeathAge: 67},
		Options: []PensionAnnuityOption{
			{ID: "js_100", MonthlyBenefit: USDFromCents(2000_00), SurvivorPctBps: 10000},
			{ID: "single_life", MonthlyBenefit: USDFromCents(2000_00), SurvivorPctBps: 0},
		},
		DiscountRateBps:            pensionIntPtr(400),
		InflationBps:               pensionIntPtr(200),
		OtherOrdinaryIncome:        pensionUSDPtr(40000_00),
		OtherOrdinaryIncomeIndexed: true,
		IncludeYearlySchedule:      true,
	}

	res, err := ComparePensionElections(context.Background(), req)
	if err != nil {
		t.Fatalf("ComparePensionElections failed: %v", err)
	}
	base := *res.Baseline
	// Spouse dies 2030 -> widowTaxTransitionYear is 2031, primary survives to 2035.
	if base.WidowTaxTransitionYear == nil || *base.WidowTaxTransitionYear != 2031 {
		t.Fatalf("widowTaxTransitionYear = %v, want 2031", base.WidowTaxTransitionYear)
	}
	// Exact PV tie -> lower survivorPctBps (single_life) wins even though js_100 appeared first.
	if base.BestOptionID != "single_life" {
		t.Fatalf("bestOptionId = %q, want single_life on exact cent tie", base.BestOptionID)
	}
	// Because spouse never outlives primary, survivor monthly/annual floor fields are omitted.
	for _, opt := range base.Options {
		if opt.FirstYearSurvivorMonthlyGross != nil || opt.FirstYearSurvivorAnnualAfterTax != nil {
			t.Fatalf("option %q should omit survivor floor when spouse dies before primary", opt.OptionID)
		}
	}
	// Verify otherOrdinaryIncomeIndexed scales in 2027 (+2% of $40,000 = $40,800).
	rows := findPensionOption(t, base, "single_life").YearlyRows
	if rows[1].OtherOrdinaryIncome != USDFromCents(40800_00) {
		t.Fatalf("2027 indexed otherOrdinaryIncome = %s, want 40800.00", rows[1].OtherOrdinaryIncome)
	}

	// Verify canceled context fails fast.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ComparePensionElections(ctx, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context returned %v, want context.Canceled", err)
	}
}
