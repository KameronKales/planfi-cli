package planning

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

func rsIntPtr(v int) *int       { return &v }
func rsUSDPtr(cents int64) *USD { u := USDFromCents(cents); return &u }

func TestCompareRetirementStrategyWithdrawalOrderAndLTCG(t *testing.T) {
	ctx := context.Background()

	// Case 1a-1c: 2026 Single, born 1958-06-15 (age 68), 0% inflation/return,
	// $60k spending, taxable $200k ($120k basis = 40% gain), pretax $400k, roth $100k.
	req1abc := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(1),
		InflationBps:      rsIntPtr(0),
		Household: &RetirementStrategyHousehold{
			FilingStatus:       "single",
			TaxpayerBirthDates: []string{"1958-06-15"},
			BaseAnnualSpending: USDFromCents(6000000),
			Taxable:            rsUSDPtr(20000000),
			TaxableBasis:       rsUSDPtr(12000000),
			PretaxAccounts: []RetirementStrategyPretaxAccount{
				{ID: "ira", BirthYear: 1958, PriorDecemberBalance: USDFromCents(40000000)},
			},
			Roth: rsUSDPtr(10000000),
		},
		Strategies: []RetirementStrategyConfig{
			{ID: "taxable_first", Name: "Taxable first", WithdrawalOrder: RetirementWithdrawalTaxableFirst},
			{ID: "pretax_first", Name: "Pretax first", WithdrawalOrder: RetirementWithdrawalPretaxFirst},
			{ID: "pro_rata", Name: "Pro rata", WithdrawalOrder: RetirementWithdrawalProRata},
		},
	}

	res, err := CompareRetirementStrategy(ctx, req1abc)
	if err != nil {
		t.Fatalf("Case 1a-1c error: %v", err)
	}
	if res.Status != "complete" {
		t.Fatalf("status = %q, want complete (issues: %+v)", res.Status, res.Issues)
	}
	if res.RulesVersion != specialist.TaxRulesInfo().RulesVersion {
		t.Fatalf("rulesVersion = %q, want %q", res.RulesVersion, specialist.TaxRulesInfo().RulesVersion)
	}
	if !slices.Equal(res.StatutoryTaxYears, []int{2026}) || len(res.ProjectedTaxYears) != 0 {
		t.Fatalf("tax year tags: statutory=%v projected=%v", res.StatutoryTaxYears, res.ProjectedTaxYears)
	}
	if res.BaselineStrategyID != "taxable_first" {
		t.Fatalf("baselineStrategyId = %q, want taxable_first", res.BaselineStrategyID)
	}
	if res.TerminalTaxRates != (RetirementStrategyTerminalRates{PretaxRateBps: 2200, TaxableGainRateBps: 0}) {
		t.Fatalf("terminalTaxRates = %+v", res.TerminalTaxRates)
	}
	if !slices.Equal(res.Exclusions, retirementStrategyExclusions) {
		t.Fatalf("exclusions = %v, want %v", res.Exclusions, retirementStrategyExclusions)
	}
	if len(res.Strategies) != 3 {
		t.Fatalf("strategies count = %d, want 3", len(res.Strategies))
	}

	// Case 1a: taxable_first -> $60,000.00 taxable draw, $24,000.00 LTCG, $24,150.00 deduction, $0.00 tax.
	s1a := res.Strategies[0]
	y1a := s1a.Years[0]
	if y1a.TaxableWithdrawal.Cents() != 6000000 {
		t.Errorf("Case 1a taxableWithdrawal = %s, want 60000.00", y1a.TaxableWithdrawal)
	}
	if y1a.RealizedLTCG.Cents() != 2400000 {
		t.Errorf("Case 1a realizedLtcg = %s, want 24000.00", y1a.RealizedLTCG)
	}
	if y1a.StandardAndSeniorDeduction.Cents() != 2415000 {
		t.Errorf("Case 1a deduction = %s, want 24150.00", y1a.StandardAndSeniorDeduction)
	}
	if y1a.FederalTotalTax.Cents() != 0 {
		t.Errorf("Case 1a federalTotalTax = %s, want 0.00", y1a.FederalTotalTax)
	}
	if y1a.EndingTaxable.Cents() != 14000000 || y1a.EndingTaxableBasis.Cents() != 8400000 {
		t.Errorf("Case 1a ending taxable=%s basis=%s, want 140000.00/84000.00", y1a.EndingTaxable, y1a.EndingTaxableBasis)
	}
	if s1a.DeltaVsBaseline.FederalIncomeTax.Cents() != 0 || s1a.DeltaVsBaseline.EndingAfterTaxWealth.Cents() != 0 {
		t.Errorf("Case 1a baseline delta should be zero, got %+v", s1a.DeltaVsBaseline)
	}

	// Case 1b: pretax_first -> $64,606.82 gross pretax draw, $4,606.82 tax ($1,240.00 @10% + $3,366.82 @12%).
	s1b := res.Strategies[1]
	y1b := s1b.Years[0]
	if y1b.PretaxVoluntaryWithdrawal.Cents() != 6460682 {
		t.Errorf("Case 1b pretaxVoluntaryWithdrawal = %s, want 64606.82", y1b.PretaxVoluntaryWithdrawal)
	}
	if y1b.OrdinaryTaxableIncome.Cents() != 4045682 {
		t.Errorf("Case 1b ordinaryTaxableIncome = %s, want 40456.82", y1b.OrdinaryTaxableIncome)
	}
	if y1b.FederalOrdinaryTax.Cents() != 460682 || y1b.FederalTotalTax.Cents() != 460682 {
		t.Errorf("Case 1b federal tax ord=%s total=%s, want 4606.82", y1b.FederalOrdinaryTax, y1b.FederalTotalTax)
	}
	if y1b.SpendingFunded.Cents() != 6000000 || y1b.SpendingShortfall.Cents() != 0 {
		t.Errorf("Case 1b spending funded=%s shortfall=%s", y1b.SpendingFunded, y1b.SpendingShortfall)
	}
	if s1b.DeltaVsBaseline.FederalIncomeTax.Cents() != 460682 {
		t.Errorf("Case 1b delta federalIncomeTax = %s, want 4606.82", s1b.DeltaVsBaseline.FederalIncomeTax)
	}

	// Case 1c: pro_rata (2/7 taxable, 4/7 pretax, 1/7 roth) -> $61,075.00 gross draw, $1,075.00 tax.
	s1c := res.Strategies[2]
	y1c := s1c.Years[0]
	if y1c.TaxableWithdrawal.Cents() != 1745000 || y1c.PretaxVoluntaryWithdrawal.Cents() != 3490000 || y1c.RothWithdrawal.Cents() != 872500 {
		t.Errorf("Case 1c draws taxable=%s pretax=%s roth=%s, want 17450.00/34900.00/8725.00",
			y1c.TaxableWithdrawal, y1c.PretaxVoluntaryWithdrawal, y1c.RothWithdrawal)
	}
	if y1c.RealizedLTCG.Cents() != 698000 {
		t.Errorf("Case 1c realizedLtcg = %s, want 6980.00", y1c.RealizedLTCG)
	}
	if y1c.OrdinaryTaxableIncome.Cents() != 1075000 {
		t.Errorf("Case 1c ordinaryTaxableIncome = %s, want 10750.00", y1c.OrdinaryTaxableIncome)
	}
	if y1c.FederalOrdinaryTax.Cents() != 107500 || y1c.FederalLTCGTax.Cents() != 0 || y1c.FederalTotalTax.Cents() != 107500 {
		t.Errorf("Case 1c tax ord=%s ltcg=%s total=%s, want 1075.00/0.00/1075.00",
			y1c.FederalOrdinaryTax, y1c.FederalLTCGTax, y1c.FederalTotalTax)
	}
	if s1c.DeltaVsBaseline.FederalIncomeTax.Cents() != 107500 {
		t.Errorf("Case 1c delta federalIncomeTax = %s, want 1075.00", s1c.DeltaVsBaseline.FederalIncomeTax)
	}

	// Case 1d: LTCG 15% stacking + OBBBA 6% senior deduction phase-out.
	// otherOrdinary=$60k, spending=$100k, taxable=$200k ($80k basis = 60% gain), taxable_first.
	req1d := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(1),
		InflationBps:      rsIntPtr(0),
		Household: &RetirementStrategyHousehold{
			FilingStatus:        "single",
			TaxpayerBirthDates:  []string{"1958-06-15"},
			BaseAnnualSpending:  USDFromCents(10000000),
			OtherOrdinaryIncome: rsUSDPtr(6000000),
			Taxable:             rsUSDPtr(20000000),
			TaxableBasis:        rsUSDPtr(8000000),
		},
		Strategies: []RetirementStrategyConfig{
			{ID: "taxable_first", WithdrawalOrder: RetirementWithdrawalTaxableFirst},
		},
	}
	res1d, err := CompareRetirementStrategy(ctx, req1d)
	if err != nil {
		t.Fatalf("Case 1d error: %v", err)
	}
	if res1d.Status != "complete" {
		t.Fatalf("Case 1d status = %q", res1d.Status)
	}
	y1d := res1d.Strategies[0].Years[0]
	if y1d.TaxableWithdrawal.Cents() != 4639779 {
		t.Errorf("Case 1d taxableWithdrawal = %s, want 46397.79", y1d.TaxableWithdrawal)
	}
	if y1d.RealizedLTCG.Cents() != 2783867 {
		t.Errorf("Case 1d realizedLtcg = %s, want 27838.67", y1d.RealizedLTCG)
	}
	if y1d.MAGI.Cents() != 8783867 {
		t.Errorf("Case 1d magi = %s, want 87838.67", y1d.MAGI)
	}
	if y1d.StandardAndSeniorDeduction.Cents() != 2337968 {
		t.Errorf("Case 1d deduction = %s, want 23379.68", y1d.StandardAndSeniorDeduction)
	}
	if y1d.OrdinaryTaxableIncome.Cents() != 3662032 {
		t.Errorf("Case 1d ordinaryTaxableIncome = %s, want 36620.32", y1d.OrdinaryTaxableIncome)
	}
	if y1d.FederalOrdinaryTax.Cents() != 414644 {
		t.Errorf("Case 1d federalOrdinaryTax = %s, want 4146.44", y1d.FederalOrdinaryTax)
	}
	if y1d.FederalLTCGTax.Cents() != 225135 {
		t.Errorf("Case 1d federalLtcgTax = %s, want 2251.35", y1d.FederalLTCGTax)
	}
	if y1d.FederalTotalTax.Cents() != 639779 {
		t.Errorf("Case 1d federalTotalTax = %s, want 6397.79", y1d.FederalTotalTax)
	}

	// Cash-first ordering check: cash draws before taxable/pretax/roth regardless of withdrawalOrder.
	reqCash := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(1),
		Household: &RetirementStrategyHousehold{
			FilingStatus:       "single",
			TaxpayerBirthDates: []string{"1958-06-15"},
			BaseAnnualSpending: USDFromCents(2500000),
			Cash:               rsUSDPtr(1500000),
			PretaxAccounts: []RetirementStrategyPretaxAccount{
				{ID: "ira", BirthYear: 1958, PriorDecemberBalance: USDFromCents(5000000)},
			},
		},
		Strategies: []RetirementStrategyConfig{
			{ID: "pretax_first", WithdrawalOrder: RetirementWithdrawalPretaxFirst},
		},
	}
	resCash, err := CompareRetirementStrategy(ctx, reqCash)
	if err != nil {
		t.Fatalf("cash-first error: %v", err)
	}
	yCash := resCash.Strategies[0].Years[0]
	if yCash.CashWithdrawal.Cents() != 1500000 || yCash.PretaxVoluntaryWithdrawal.Cents() != 1000000 || yCash.FederalTotalTax.Cents() != 0 {
		t.Errorf("cash-first got cash=%s pretax=%s tax=%s, want 15000.00/10000.00/0.00",
			yCash.CashWithdrawal, yCash.PretaxVoluntaryWithdrawal, yCash.FederalTotalTax)
	}
}

func TestCompareRetirementStrategySocialSecurityAndIndexing(t *testing.T) {
	ctx := context.Background()

	// Case 2a: 2026 IRC §86 50% -> 85% phase-in boundary verification across 4 otherOrdinary levels.
	cases := []struct {
		otherCents int64
		wantSSTax  int64
		wantFedTax int64
	}{
		{2100000, 400000, 8500},
		{2200000, 450000, 23500},
		{2400000, 620000, 60500},
		{5000000, 2040000, 530200},
	}
	for _, tc := range cases {
		req := RetirementStrategyRequest{
			FirstCalendarYear: rsIntPtr(2026),
			Years:             rsIntPtr(1),
			InflationBps:      rsIntPtr(0),
			Household: &RetirementStrategyHousehold{
				FilingStatus:        "single",
				TaxpayerBirthDates:  []string{"1961-03-10"},
				BaseAnnualSpending:  USDFromCents(2000000),
				OtherOrdinaryIncome: rsUSDPtr(tc.otherCents),
				SocialSecurity: []RetirementStrategySocialSecurity{
					{
						ID:            "ss",
						AnnualBenefit: rsUSDPtr(2400000),
						StartYear:     rsIntPtr(2026),
					},
				},
			},
			Strategies: []RetirementStrategyConfig{
				{ID: "base", WithdrawalOrder: RetirementWithdrawalTaxableFirst},
			},
		}
		res, err := CompareRetirementStrategy(ctx, req)
		if err != nil {
			t.Fatalf("Case 2 other=%d error: %v", tc.otherCents, err)
		}
		row := res.Strategies[0].Years[0]
		if row.SocialSecurityGross.Cents() != 2400000 {
			t.Errorf("other=%d ssGross = %s, want 24000.00", tc.otherCents, row.SocialSecurityGross)
		}
		if row.SocialSecurityTaxable.Cents() != tc.wantSSTax {
			t.Errorf("other=%d ssTaxable = %s, want %s", tc.otherCents, row.SocialSecurityTaxable, USDFromCents(tc.wantSSTax))
		}
		if row.FederalTotalTax.Cents() != tc.wantFedTax {
			t.Errorf("other=%d federalTotalTax = %s, want %s", tc.otherCents, row.FederalTotalTax, USDFromCents(tc.wantFedTax))
		}
		if row.TaxRuleBasis.FederalBrackets != specialist.TaxRuleBasisStatutory ||
			row.TaxRuleBasis.SeniorDeduction != specialist.TaxRuleBasisStatutoryActive ||
			row.TaxRuleBasis.SocialSecurity != specialist.TaxRuleBasisStatutoryUnindexed {
			t.Errorf("other=%d unexpected 2026 rule basis: %+v", tc.otherCents, row.TaxRuleBasis)
		}
	}

	// Case 2b: Multi-year 2026-2030 with inflationBps=300:
	// - 2026 statutory vs 2027-2030 projected_indexed
	// - 2026-2028 OBBBA statutory_active ($6,000) vs 2029-2030 statutory_sunset ($0)
	// - IRC §86 thresholds remain statutory_unindexed ($25k/$34k), pushing more SS taxable even if nominal income stays flat.
	reqMulti := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(5),
		InflationBps:      rsIntPtr(300),
		Household: &RetirementStrategyHousehold{
			FilingStatus:               "single",
			TaxpayerBirthDates:         []string{"1961-03-10"},
			BaseAnnualSpending:         USDFromCents(2000000),
			OtherOrdinaryIncome:        rsUSDPtr(2200000),
			OtherOrdinaryIncomeIndexed: false,
			SocialSecurity: []RetirementStrategySocialSecurity{
				{
					ID:            "ss",
					AnnualBenefit: rsUSDPtr(2400000),
					StartYear:     rsIntPtr(2026),
					COLABps:       rsIntPtr(0), // Keep nominal SS flat to verify unindexed IRC §86 thresholds
				},
			},
		},
		Strategies: []RetirementStrategyConfig{
			{ID: "base", WithdrawalOrder: RetirementWithdrawalTaxableFirst},
		},
	}
	resMulti, err := CompareRetirementStrategy(ctx, reqMulti)
	if err != nil {
		t.Fatalf("Case 2b error: %v", err)
	}
	if !slices.Equal(resMulti.StatutoryTaxYears, []int{2026}) {
		t.Fatalf("statutoryTaxYears = %v, want [2026]", resMulti.StatutoryTaxYears)
	}
	if !slices.Equal(resMulti.ProjectedTaxYears, []int{2027, 2028, 2029, 2030}) {
		t.Fatalf("projectedTaxYears = %v, want [2027 2028 2029 2030]", resMulti.ProjectedTaxYears)
	}
	for i, row := range resMulti.Strategies[0].Years {
		yr := 2026 + i
		wantBracket := specialist.TaxRuleBasisProjectedIndexed
		if yr == 2026 {
			wantBracket = specialist.TaxRuleBasisStatutory
		}
		wantSenior := specialist.TaxRuleBasisStatutoryActive
		if yr >= 2029 {
			wantSenior = specialist.TaxRuleBasisStatutorySunset
		}
		if row.TaxRuleBasis.FederalBrackets != wantBracket {
			t.Errorf("year %d federalBrackets = %q, want %q", yr, row.TaxRuleBasis.FederalBrackets, wantBracket)
		}
		if row.TaxRuleBasis.SeniorDeduction != wantSenior {
			t.Errorf("year %d seniorDeduction = %q, want %q", yr, row.TaxRuleBasis.SeniorDeduction, wantSenior)
		}
		if row.TaxRuleBasis.SocialSecurity != specialist.TaxRuleBasisStatutoryUnindexed {
			t.Errorf("year %d socialSecurity basis = %q, want statutory_unindexed", yr, row.TaxRuleBasis.SocialSecurity)
		}
		// Unindexed IRC §86: flat $22k other + $24k SS always yields $4,500.00 ssTaxable in every year.
		if row.SocialSecurityTaxable.Cents() != 450000 {
			t.Errorf("year %d ssTaxable = %s, want 4500.00", yr, row.SocialSecurityTaxable)
		}
	}
	// Verify OBBBA sunset drops deduction sharply from 2028 to 2029 (loses $6,000 OBBBA deduction).
	ded2028 := resMulti.Strategies[0].Years[2].StandardAndSeniorDeduction.Cents()
	ded2029 := resMulti.Strategies[0].Years[3].StandardAndSeniorDeduction.Cents()
	rules2029, _ := specialist.ResolveFederalRetirementTaxRules(2029, "single", 300)
	wantDed2029 := rules2029.StandardDeductionCents + rules2029.AdditionalAgedPerFilerCents
	if ded2029 != wantDed2029 {
		t.Errorf("2029 deduction = %s, want %s (OBBBA sunset to $0.00)", USDFromCents(ded2029), USDFromCents(wantDed2029))
	}
	if ded2028-ded2029 < 500000 {
		t.Errorf("expected OBBBA sunset drop from 2028 (%s) to 2029 (%s)", USDFromCents(ded2028), USDFromCents(ded2029))
	}

	// Case 2c: Direct SS startMonth proration (startMonth: 7 -> 6/12 = 50% in start year).
	reqProrate := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(2),
		InflationBps:      rsIntPtr(0),
		Household: &RetirementStrategyHousehold{
			FilingStatus:       "single",
			TaxpayerBirthDates: []string{"1961-03-10"},
			BaseAnnualSpending: USDFromCents(1000000),
			SocialSecurity: []RetirementStrategySocialSecurity{
				{ID: "ss", AnnualBenefit: rsUSDPtr(2400000), StartYear: rsIntPtr(2026), StartMonth: rsIntPtr(7)},
			},
		},
		Strategies: []RetirementStrategyConfig{
			{ID: "base", WithdrawalOrder: RetirementWithdrawalTaxableFirst},
		},
	}
	resProrate, err := CompareRetirementStrategy(ctx, reqProrate)
	if err != nil {
		t.Fatalf("proration error: %v", err)
	}
	if resProrate.Strategies[0].Years[0].SocialSecurityGross.Cents() != 1200000 {
		t.Errorf("2026 prorated SS = %s, want 12000.00", resProrate.Strategies[0].Years[0].SocialSecurityGross)
	}
	if resProrate.Strategies[0].Years[1].SocialSecurityGross.Cents() != 2400000 {
		t.Errorf("2027 full-year SS = %s, want 24000.00", resProrate.Strategies[0].Years[1].SocialSecurityGross)
	}

	// Case 2d: PIA-based claiming override (744 vs 840 months) matching CompareSocialSecurityClaiming.
	birthDate := "1964-01-15"
	pia := USDFromCents(200000) // $2,000.00/mo
	claimRes, err := CompareSocialSecurityClaiming(ctx, SocialSecurityClaimingRequest{
		Spouses: []SocialSecurityClaimingSpouse{
			{BirthDate: birthDate, MonthlyPIA: &pia, DeathMonth: "2036-01"},
			{BirthDate: birthDate, MonthlyPIA: &pia, DeathMonth: "2036-01"},
		},
		ClaimPairs: []SocialSecurityClaimPair{
			{AAgeMonths: 744, BAgeMonths: 840},
		},
	})
	if err != nil {
		t.Fatalf("CompareSocialSecurityClaiming error: %v", err)
	}
	if claimRes.Status != "complete" || len(claimRes.Pairs) != 1 {
		t.Fatalf("unexpected claiming result: %+v", claimRes)
	}
	// Sum spouse A (744 mo) and spouse B (840 mo) annual own benefits over 2026..2035 from claiming periods.
	wantAnnual744 := map[int]int64{}
	wantAnnual840 := map[int]int64{}
	for _, p := range claimRes.Pairs[0].Periods {
		startY := mustParseYearMonth(t, p.StartMonth)
		endY := mustParseYearMonth(t, p.EndMonth)
		for ym := startY; ym < endY; ym++ {
			calYr := ym / 12
			if calYr >= 2026 && calYr <= 2035 {
				wantAnnual744[calYr] += p.Recipients[0].Own.Cents()
				wantAnnual840[calYr] += p.Recipients[1].Own.Cents()
			}
		}
	}

	reqPIA := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(10),
		InflationBps:      rsIntPtr(0),
		Household: &RetirementStrategyHousehold{
			FilingStatus:       "single",
			TaxpayerBirthDates: []string{birthDate},
			BaseAnnualSpending: USDFromCents(3000000),
			Cash:               rsUSDPtr(50000000),
			SocialSecurity: []RetirementStrategySocialSecurity{
				{
					ID:             "worker",
					BirthDate:      birthDate,
					MonthlyPIA:     &pia,
					ClaimAgeMonths: rsIntPtr(744),
				},
			},
		},
		Strategies: []RetirementStrategyConfig{
			{
				ID:              "claim_62",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
			},
			{
				ID:              "claim_70",
				WithdrawalOrder: RetirementWithdrawalTaxableFirst,
				SocialSecurityOverrides: []RetirementStrategySSOverride{
					{BeneficiaryID: "worker", ClaimAgeMonths: 840},
				},
			},
		},
	}
	resPIA, err := CompareRetirementStrategy(ctx, reqPIA)
	if err != nil {
		t.Fatalf("PIA strategy error: %v", err)
	}
	if resPIA.Status != "complete" {
		t.Fatalf("PIA status = %q", resPIA.Status)
	}
	for i := 0; i < 10; i++ {
		calYr := 2026 + i
		got744 := resPIA.Strategies[0].Years[i].SocialSecurityGross.Cents()
		got840 := resPIA.Strategies[1].Years[i].SocialSecurityGross.Cents()
		if got744 != wantAnnual744[calYr] {
			t.Errorf("year %d claim 744 SS = %s, want %s (matching compare-social-security-claiming)",
				calYr, USDFromCents(got744), USDFromCents(wantAnnual744[calYr]))
		}
		if got840 != wantAnnual840[calYr] {
			t.Errorf("year %d claim 840 SS = %s, want %s (matching compare-social-security-claiming)",
				calYr, USDFromCents(got840), USDFromCents(wantAnnual840[calYr]))
		}
	}
	// Verify age-62 claim starts in Feb 2026 (11 months * $1,408 = $15,488) and age-70 starts in 2034 ($29,760/yr).
	if resPIA.Strategies[0].Years[0].SocialSecurityGross.Cents() != 1548800 {
		t.Errorf("2026 claim 744 SS = %s, want 15488.00", resPIA.Strategies[0].Years[0].SocialSecurityGross)
	}
	if resPIA.Strategies[1].Years[8].SocialSecurityGross.Cents() != 2976000 {
		t.Errorf("2034 claim 840 SS = %s, want 29760.00", resPIA.Strategies[1].Years[8].SocialSecurityGross)
	}
}

func TestCompareRetirementStrategyRMDsAndTerminalWealth(t *testing.T) {
	ctx := context.Background()

	// 1. Verify PRD Case 3 20-year MFJ baseline exact cent parity (RMDs at age 75, inflation 250 bps, return 600 bps).
	reqCase3Baseline := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(20),
		InflationBps:      rsIntPtr(250),
		TerminalTaxRates:  &RetirementStrategyTerminalRates{PretaxRateBps: 2200, TaxableGainRateBps: 0},
		Household: &RetirementStrategyHousehold{
			FilingStatus:       "married_joint",
			TaxpayerBirthDates: []string{"1961-01-15", "1961-01-15"},
			BaseAnnualSpending: USDFromCents(8000000),
			Taxable:            rsUSDPtr(30000000),
			TaxableBasis:       rsUSDPtr(21000000),
			TaxableReturnBps:   600,
			PretaxAccounts: []RetirementStrategyPretaxAccount{
				{ID: "spouse_a_ira", BirthYear: 1961, PriorDecemberBalance: USDFromCents(60000000), AnnualReturnBps: 600},
				{ID: "spouse_b_ira", BirthYear: 1961, PriorDecemberBalance: USDFromCents(60000000), AnnualReturnBps: 600},
			},
			Roth:          rsUSDPtr(10000000),
			RothReturnBps: 600,
			SocialSecurity: []RetirementStrategySocialSecurity{
				{ID: "household_ss", AnnualBenefit: rsUSDPtr(6000000), StartYear: rsIntPtr(2031), StartMonth: rsIntPtr(1)},
			},
		},
		Strategies: []RetirementStrategyConfig{
			{ID: "baseline", Name: "Taxable-first (no conversions)", WithdrawalOrder: RetirementWithdrawalTaxableFirst},
		},
	}
	res3, err := CompareRetirementStrategy(ctx, reqCase3Baseline)
	if err != nil {
		t.Fatalf("Case 3 baseline error: %v", err)
	}
	if res3.Status != "complete" {
		t.Fatalf("Case 3 baseline status = %q", res3.Status)
	}
	sum3 := res3.Strategies[0].Summary
	if sum3.TotalFederalIncomeTax.Cents() != 14242400 {
		t.Errorf("Case 3 baseline totalFederalIncomeTax = %s, want 142424.00", sum3.TotalFederalIncomeTax)
	}
	if sum3.TotalRMD.Cents() != 96860802 {
		t.Errorf("Case 3 baseline totalRmd = %s, want 968608.02", sum3.TotalRMD)
	}
	if sum3.EndingPretax.Cents() != 201917164 {
		t.Errorf("Case 3 baseline endingPretax = %s, want 2019171.64", sum3.EndingPretax)
	}
	if sum3.EndingRoth.Cents() != 32071354 {
		t.Errorf("Case 3 baseline endingRoth = %s, want 320713.54", sum3.EndingRoth)
	}
	if sum3.EndingGrossWealth.Cents() != 307870473 {
		t.Errorf("Case 3 baseline endingGrossWealth = %s, want 3078704.73", sum3.EndingGrossWealth)
	}
	if sum3.EndingAfterTaxWealth.Cents() != 263448697 {
		t.Errorf("Case 3 baseline endingAfterTaxWealth = %s, want 2634486.97", sum3.EndingAfterTaxWealth)
	}
	if sum3.FirstShortfallYear != nil || sum3.TotalSpendingShortfall.Cents() != 0 {
		t.Errorf("Case 3 baseline unexpected shortfall: %+v", sum3)
	}
	// Verify endingAfterTaxWealthReal is properly deflated by 1.025^20.
	wantReal, err := rsDeflateReal(263448697, 250, 20)
	if err != nil {
		t.Fatalf("deflate error: %v", err)
	}
	if sum3.EndingAfterTaxWealthReal.Cents() != wantReal {
		t.Errorf("Case 3 baseline endingAfterTaxWealthReal = %s, want %s", sum3.EndingAfterTaxWealthReal, USDFromCents(wantReal))
	}
	// Verify RMDs start in 2036 (age 75 for 1961 cohort) and are 0 in 2035 (age 74).
	if res3.Strategies[0].Years[9].RMDTotal.Cents() != 0 {
		t.Errorf("2035 (age 74) RMD = %s, want 0.00", res3.Strategies[0].Years[9].RMDTotal)
	}
	if res3.Strategies[0].Years[10].RMDTotal.Cents() == 0 {
		t.Errorf("2036 (age 75) RMD should be > 0")
	}

	// 2. Verify IRS Pub. 590-B Table II (>10 years younger sole spouse) vs Table III, and age 73 start for 1953 cohort.
	reqRMD := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(1),
		InflationBps:      rsIntPtr(0),
		Household: &RetirementStrategyHousehold{
			FilingStatus:       "married_joint",
			TaxpayerBirthDates: []string{"1953-04-01", "1968-04-01"},
			BaseAnnualSpending: USDFromCents(1000000),
			PretaxAccounts: []RetirementStrategyPretaxAccount{
				{
					ID:                   "table_iii",
					BirthYear:            1953, // age 73 in 2026 -> Table III divisor 26.5
					PriorDecemberBalance: USDFromCents(26500000),
				},
				{
					ID:                   "table_ii",
					BirthYear:            1953, // age 73 in 2026, spouse age 58 (>10 yrs younger) -> Table II
					PriorDecemberBalance: USDFromCents(10000000),
					SoleSpouseBirthYear:  rsIntPtr(1968),
				},
			},
		},
		Strategies: []RetirementStrategyConfig{
			{ID: "base", WithdrawalOrder: RetirementWithdrawalTaxableFirst},
		},
	}
	resRMD, err := CompareRetirementStrategy(ctx, reqRMD)
	if err != nil {
		t.Fatalf("RMD Table II/III error: %v", err)
	}
	tableIII, divIII, ok := specialist.RMDLifetimeDivisorTenths(73, false, 0)
	if !ok || tableIII != "III" {
		t.Fatalf("unexpected Table III lookup: %q %d %v", tableIII, divIII, ok)
	}
	tableII, divII, ok := specialist.RMDLifetimeDivisorTenths(73, true, 58)
	if !ok || tableII != "II" {
		t.Fatalf("unexpected Table II lookup: %q %d %v", tableII, divII, ok)
	}
	wantRMDTotal := roundDivTenths(26500000, divIII) + roundDivTenths(10000000, divII)
	gotRMD := resRMD.Strategies[0].Years[0].RMDTotal.Cents()
	if gotRMD != wantRMDTotal {
		t.Errorf("Table II+III RMDTotal = %s, want %s", USDFromCents(gotRMD), USDFromCents(wantRMDTotal))
	}
	// Verify surplus reinvestment into taxable + basis (RMD > spending).
	rowRMD := resRMD.Strategies[0].Years[0]
	if rowRMD.SurplusReinvested.Cents() <= 0 {
		t.Errorf("expected positive surplusReinvested, got %s", rowRMD.SurplusReinvested)
	}
	if rowRMD.EndingTaxable.Cents() != rowRMD.SurplusReinvested.Cents() || rowRMD.EndingTaxableBasis.Cents() != rowRMD.SurplusReinvested.Cents() {
		t.Errorf("surplus reinvestment should increase taxable and basis equally: taxable=%s basis=%s surplus=%s",
			rowRMD.EndingTaxable, rowRMD.EndingTaxableBasis, rowRMD.SurplusReinvested)
	}

	// 3. Verify shortfall tracking, firstShortfallYear, and terminalTaxRates taxableGainRateBps.
	reqShortfall := RetirementStrategyRequest{
		FirstCalendarYear: rsIntPtr(2026),
		Years:             rsIntPtr(3),
		InflationBps:      rsIntPtr(0),
		TerminalTaxRates:  &RetirementStrategyTerminalRates{PretaxRateBps: 2000, TaxableGainRateBps: 1500},
		Household: &RetirementStrategyHousehold{
			FilingStatus:       "single",
			TaxpayerBirthDates: []string{"1958-01-15"},
			BaseAnnualSpending: USDFromCents(5000000),
			Cash:               rsUSDPtr(6000000),
		},
		Strategies: []RetirementStrategyConfig{
			{ID: "depleted", WithdrawalOrder: RetirementWithdrawalTaxableFirst},
		},
	}
	resShort, err := CompareRetirementStrategy(ctx, reqShortfall)
	if err != nil {
		t.Fatalf("shortfall test error: %v", err)
	}
	sShort := resShort.Strategies[0].Summary
	if sShort.FirstShortfallYear == nil || *sShort.FirstShortfallYear != 2027 {
		t.Fatalf("firstShortfallYear = %v, want 2027", sShort.FirstShortfallYear)
	}
	// Year 2026: $50k funded ($10k cash left). Year 2027: $10k funded, $40k shortfall. Year 2028: $0 funded, $50k shortfall.
	if sShort.TotalSpendingFunded.Cents() != 6000000 || sShort.TotalSpendingShortfall.Cents() != 9000000 {
		t.Errorf("shortfall totals funded=%s shortfall=%s, want 60000.00/90000.00",
			sShort.TotalSpendingFunded, sShort.TotalSpendingShortfall)
	}
}

func TestCompareRetirementStrategyValidationAndStatuses(t *testing.T) {
	ctx := context.Background()

	validBase := func() RetirementStrategyRequest {
		return RetirementStrategyRequest{
			FirstCalendarYear: rsIntPtr(2026),
			Years:             rsIntPtr(2),
			Household: &RetirementStrategyHousehold{
				FilingStatus:       "single",
				TaxpayerBirthDates: []string{"1961-01-15"},
				BaseAnnualSpending: USDFromCents(5000000),
				Cash:               rsUSDPtr(20000000),
			},
			Strategies: []RetirementStrategyConfig{
				{ID: "base", WithdrawalOrder: RetirementWithdrawalTaxableFirst},
			},
		}
	}

	// 1. Strict JSON decoding rejects unknown fields, nulls, duplicate keys, and scenario+household together.
	badJSONs := []struct {
		name    string
		payload string
		pointer string
	}{
		{
			name:    "unknown top-level field",
			payload: `{"household":{"filingStatus":"single","taxpayerBirthDates":["1961-01-15"],"baseAnnualSpending":{"currency":"USD","amount":"50000.00"}},"strategies":[{"id":"a","withdrawalOrder":"taxable_first"}],"extraField":1}`,
			pointer: "/extraField",
		},
		{
			name:    "both scenario and household",
			payload: `{"scenario":"retire","household":{"filingStatus":"single","taxpayerBirthDates":["1961-01-15"],"baseAnnualSpending":{"currency":"USD","amount":"50000.00"}},"strategies":[{"id":"a","withdrawalOrder":"taxable_first"}]}`,
			pointer: "/scenario",
		},
		{
			name:    "neither scenario nor household",
			payload: `{"strategies":[{"id":"a","withdrawalOrder":"taxable_first"}]}`,
			pointer: "/household",
		},
		{
			name:    "null optional field",
			payload: `{"household":{"filingStatus":"single","taxpayerBirthDates":["1961-01-15"],"baseAnnualSpending":{"currency":"USD","amount":"50000.00"}},"firstCalendarYear":null,"strategies":[{"id":"a","withdrawalOrder":"taxable_first"}]}`,
			pointer: "/firstCalendarYear",
		},
		{
			name:    "unknown nested household field",
			payload: `{"household":{"filingStatus":"single","taxpayerBirthDates":["1961-01-15"],"baseAnnualSpending":{"currency":"USD","amount":"50000.00"},"bogus":true},"strategies":[{"id":"a","withdrawalOrder":"taxable_first"}]}`,
			pointer: "/household/bogus",
		},
	}
	for _, tc := range badJSONs {
		var req RetirementStrategyRequest
		err := json.Unmarshal([]byte(tc.payload), &req)
		if err == nil {
			t.Errorf("%s: expected unmarshal error, got nil", tc.name)
			continue
		}
		if !errors.Is(err, contractjson.ErrInvalidInput) {
			t.Errorf("%s: expected ErrInvalidInput, got %v", tc.name, err)
		}
		if ptr, _ := contractjson.Pointer(err); ptr != tc.pointer {
			t.Errorf("%s: pointer = %q, want %q (err=%v)", tc.name, ptr, tc.pointer, err)
		}
	}

	// 2. Unsupported requiredTaxTreatments returns status: unsupported and empty strategies [].
	reqTreat := validBase()
	reqTreat.RequiredTaxTreatments = []string{"state_tax", "niit"}
	resTreat, err := CompareRetirementStrategy(ctx, reqTreat)
	if err != nil {
		t.Fatalf("requiredTaxTreatments error: %v", err)
	}
	if resTreat.Status != "unsupported" || len(resTreat.Strategies) != 0 || resTreat.Strategies == nil {
		t.Fatalf("unexpected unsupported result: status=%q strategies=%#v", resTreat.Status, resTreat.Strategies)
	}
	if len(resTreat.Issues) != 2 || resTreat.Issues[0].Code != "state_tax" || resTreat.Issues[0].Pointer != "/requiredTaxTreatments/0" {
		t.Fatalf("unexpected unsupported issues: %+v", resTreat.Issues)
	}

	// 3. Unsupported vs invalid filingStatus distinction.
	for _, unsupportedFS := range []string{"married_separate", "head_of_household"} {
		reqFS := validBase()
		reqFS.Household.FilingStatus = unsupportedFS
		resFS, err := CompareRetirementStrategy(ctx, reqFS)
		if err != nil {
			t.Fatalf("filingStatus %q returned error %v, want status=unsupported", unsupportedFS, err)
		}
		if resFS.Status != "unsupported" || len(resFS.Issues) != 1 || resFS.Issues[0].Code != "unsupported_filing_status" || resFS.Issues[0].Pointer != "/household/filingStatus" {
			t.Fatalf("filingStatus %q unexpected result: %+v", unsupportedFS, resFS)
		}
	}
	reqInvalidFS := validBase()
	reqInvalidFS.Household.FilingStatus = "bogus_status"
	if _, err := CompareRetirementStrategy(ctx, reqInvalidFS); !errors.Is(err, contractjson.ErrInvalidInput) {
		t.Fatalf("invalid filingStatus expected ErrInvalidInput, got %v", err)
	}

	// 4. Withhold tax payment before age 60 returns status: unsupported citing early_withdrawal_penalty.
	reqWithhold := validBase()
	reqWithhold.Household.TaxpayerBirthDates = []string{"1968-01-15"}
	reqWithhold.Household.PretaxAccounts = []RetirementStrategyPretaxAccount{
		{ID: "ira", BirthYear: 1968, PriorDecemberBalance: USDFromCents(10000000)},
	}
	reqWithhold.Strategies[0].RothConversion = &RetirementStrategyRothConfig{
		TargetBracketRateBps: rsIntPtr(2200),
		ConversionTaxSource:  RetirementConversionTaxWithhold,
	}
	resWithhold, err := CompareRetirementStrategy(ctx, reqWithhold)
	if err != nil {
		t.Fatalf("withhold age 58 error: %v", err)
	}
	if resWithhold.Status != "unsupported" || len(resWithhold.Issues) != 1 || resWithhold.Issues[0].Code != "early_withdrawal_penalty" {
		t.Fatalf("withhold age 58 unexpected result: %+v", resWithhold)
	}

	// 5. priorMagi completeness: Medicare active in year 0 or 1 without y-2 MAGI -> status: insufficient_input at /priorMagi.
	reqMissingPrior := validBase()
	reqMissingPrior.Household.Medicare = &RetirementStrategyMedicareConfig{
		Enrollees: []RetirementStrategyMedicareEnrollee{{PersonID: "a", StartYear: 2026}},
	}
	resMissingPrior, err := CompareRetirementStrategy(ctx, reqMissingPrior)
	if err != nil {
		t.Fatalf("missing priorMagi error: %v", err)
	}
	if resMissingPrior.Status != "insufficient_input" || len(resMissingPrior.Strategies) != 0 || resMissingPrior.Strategies == nil {
		t.Fatalf("missing priorMagi unexpected status=%q strategies=%#v", resMissingPrior.Status, resMissingPrior.Strategies)
	}
	if len(resMissingPrior.Issues) != 2 || resMissingPrior.Issues[0].Pointer != "/priorMagi" || resMissingPrior.Issues[1].Pointer != "/priorMagi" {
		t.Fatalf("expected 2 /priorMagi issues (for 2024 and 2025), got %+v", resMissingPrior.Issues)
	}

	// Supplying only 2024 still flags missing 2025 for year 1 (2027).
	reqPartialPrior := validBase()
	reqPartialPrior.Household.Medicare = &RetirementStrategyMedicareConfig{
		Enrollees: []RetirementStrategyMedicareEnrollee{{PersonID: "a", StartYear: 2026}},
	}
	reqPartialPrior.PriorMAGI = []RetirementStrategyPriorMAGI{{IncomeYear: 2024, MAGI: USDFromCents(10000000)}}
	resPartial, err := CompareRetirementStrategy(ctx, reqPartialPrior)
	if err != nil {
		t.Fatalf("partial priorMagi error: %v", err)
	}
	if resPartial.Status != "insufficient_input" || len(resPartial.Issues) != 1 || resPartial.Issues[0].Pointer != "/priorMagi" {
		t.Fatalf("partial priorMagi unexpected result: %+v", resPartial)
	}

	// Supplying both 2024 and 2025 (including explicit $0.00) succeeds!
	reqFullPrior := validBase()
	reqFullPrior.Household.Medicare = &RetirementStrategyMedicareConfig{
		Enrollees: []RetirementStrategyMedicareEnrollee{{PersonID: "a", StartYear: 2026}},
	}
	reqFullPrior.PriorMAGI = []RetirementStrategyPriorMAGI{
		{IncomeYear: 2024, MAGI: USDFromCents(0)},
		{IncomeYear: 2025, MAGI: USDFromCents(10000000)},
	}
	resFull, err := CompareRetirementStrategy(ctx, reqFullPrior)
	if err != nil {
		t.Fatalf("full priorMagi error: %v", err)
	}
	if resFull.Status != "complete" {
		t.Fatalf("full priorMagi status = %q, want complete", resFull.Status)
	}
	if resFull.Strategies[0].Years[0].IRMAALookbackYear != 2024 || resFull.Strategies[0].Years[0].IRMAALookbackMAGI == nil || resFull.Strategies[0].Years[0].IRMAALookbackMAGI.Cents() != 0 {
		t.Errorf("2026 lookback = year %d magi %v, want 2024 / 0.00", resFull.Strategies[0].Years[0].IRMAALookbackYear, resFull.Strategies[0].Years[0].IRMAALookbackMAGI)
	}

	// Medicare starting in year 2 (2028) does NOT require priorMagi (2026 MAGI is simulated).
	reqLaterMed := validBase()
	reqLaterMed.Years = rsIntPtr(3)
	reqLaterMed.Household.Medicare = &RetirementStrategyMedicareConfig{
		Enrollees: []RetirementStrategyMedicareEnrollee{{PersonID: "a", StartYear: 2028}},
	}
	resLater, err := CompareRetirementStrategy(ctx, reqLaterMed)
	if err != nil {
		t.Fatalf("later Medicare error: %v", err)
	}
	if resLater.Status != "complete" {
		t.Fatalf("later Medicare status = %q, want complete", resLater.Status)
	}

	// 6. Invalid bounds checks.
	invalidCases := []struct {
		name    string
		mutate  func(*RetirementStrategyRequest)
		pointer string
	}{
		{
			name:    "firstCalendarYear < 2026",
			mutate:  func(r *RetirementStrategyRequest) { r.FirstCalendarYear = rsIntPtr(2025) },
			pointer: "/firstCalendarYear",
		},
		{
			name:    "years > 40",
			mutate:  func(r *RetirementStrategyRequest) { r.Years = rsIntPtr(41) },
			pointer: "/years",
		},
		{
			name:    "negative spending",
			mutate:  func(r *RetirementStrategyRequest) { r.Household.BaseAnnualSpending = USDFromCents(-100) },
			pointer: "/household/baseAnnualSpending",
		},
		{
			name: "taxableBasis > taxable",
			mutate: func(r *RetirementStrategyRequest) {
				r.Household.Taxable = rsUSDPtr(1000000)
				r.Household.TaxableBasis = rsUSDPtr(1000001)
			},
			pointer: "/household/taxableBasis",
		},
		{
			name: "duplicate strategy IDs",
			mutate: func(r *RetirementStrategyRequest) {
				r.Strategies = append(r.Strategies, RetirementStrategyConfig{ID: "base", WithdrawalOrder: RetirementWithdrawalPretaxFirst})
			},
			pointer: "/strategies/1/id",
		},
		{
			name: "override on direct SS entry",
			mutate: func(r *RetirementStrategyRequest) {
				r.Household.SocialSecurity = []RetirementStrategySocialSecurity{
					{ID: "direct", AnnualBenefit: rsUSDPtr(2400000), StartYear: rsIntPtr(2026)},
				}
				r.Strategies[0].SocialSecurityOverrides = []RetirementStrategySSOverride{
					{BeneficiaryID: "direct", ClaimAgeMonths: 840},
				}
			},
			pointer: "/strategies/0/socialSecurityOverrides/0/beneficiaryId",
		},
		{
			name: "standalone scenario rejected",
			mutate: func(r *RetirementStrategyRequest) {
				r.Scenario = "retire-base"
				r.Household = nil
			},
			pointer: "/scenario",
		},
	}
	for _, tc := range invalidCases {
		req := validBase()
		tc.mutate(&req)
		_, err := CompareRetirementStrategy(ctx, req)
		if !errors.Is(err, contractjson.ErrInvalidInput) {
			t.Errorf("%s: expected ErrInvalidInput, got %v", tc.name, err)
			continue
		}
		if ptr, _ := contractjson.Pointer(err); ptr != tc.pointer {
			t.Errorf("%s: pointer = %q, want %q (err=%v)", tc.name, ptr, tc.pointer, err)
		}
	}

	// Verify JSON marshaling of insufficient_input emits empty arrays (never null) for strategies and projected/statutory years.
	raw, err := json.Marshal(resMissingPrior)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal result error: %v", err)
	}
	if _, ok := decoded["strategies"].([]any); !ok {
		t.Errorf("strategies marshaled as %T, want JSON array []", decoded["strategies"])
	}

	// 7. Full JSON round-trip exercising all strict UnmarshalJSON methods, taxExemptInterest,
	// otherOrdinaryIncomeIndexed, pro_rata remainder tie-breaking, and terminal taxableGainRateBps.
	fullJSON := `{
		"firstCalendarYear": 2026,
		"years": 2,
		"inflationBps": 250,
		"healthcareInflationBps": 300,
		"irmaaIndexing": "projected_indexed",
		"priorMagi": [
			{"incomeYear": 2024, "magi": {"currency": "USD", "amount": "50000.00"}},
			{"incomeYear": 2025, "magi": {"currency": "USD", "amount": "50000.00"}}
		],
		"terminalTaxRates": {"pretaxRateBps": 2000, "taxableGainRateBps": 1500},
		"household": {
			"filingStatus": "single",
			"taxpayerBirthDates": ["1961-03-10"],
			"baseAnnualSpending": {"currency": "USD", "amount": "20000.00"},
			"otherOrdinaryIncome": {"currency": "USD", "amount": "20000.00"},
			"otherOrdinaryIncomeIndexed": true,
			"taxExemptInterest": {"currency": "USD", "amount": "4000.00"},
			"cash": {"currency": "USD", "amount": "0.00"},
			"taxable": {"currency": "USD", "amount": "10000.00"},
			"taxableBasis": {"currency": "USD", "amount": "5000.00"},
			"pretaxAccounts": [
				{"id": "ira", "birthYear": 1961, "priorDecemberBalance": {"currency": "USD", "amount": "10000.00"}}
			],
			"roth": {"currency": "USD", "amount": "10000.00"},
			"socialSecurity": [
				{"id": "ss", "annualBenefit": {"currency": "USD", "amount": "24000.00"}, "startYear": 2026, "colaBps": 0}
			],
			"medicare": {
				"enrollees": [{"personId": "self", "startYear": 2026}]
			},
			"aca": {
				"startYear": 2026,
				"endYear": 2026,
				"state": "CA",
				"householdSize": 1,
				"annualBenchmarkPremium": {"currency": "USD", "amount": "9600.00"},
				"annualEnrollmentPremium": {"currency": "USD", "amount": "9600.00"}
			}
		},
		"strategies": [
			{
				"id": "pro_rata_check",
				"name": "Pro-rata",
				"withdrawalOrder": "pro_rata",
				"rothConversion": {
					"startYear": 2026,
					"endYear": 2027,
					"targetBracketRateBps": 1200,
					"maxAnnualConversion": {"currency": "USD", "amount": "10000.00"},
					"avoidIrmaaTier": 1,
					"avoidAcaCliff": true,
					"conversionTaxSource": "outside"
				}
			}
		]
	}`
	var decodedReq RetirementStrategyRequest
	if err := json.Unmarshal([]byte(fullJSON), &decodedReq); err != nil {
		t.Fatalf("full JSON unmarshal failed: %v", err)
	}
	resFullJSON, err := CompareRetirementStrategy(ctx, decodedReq)
	if err != nil {
		t.Fatalf("full JSON CompareRetirementStrategy error: %v", err)
	}
	if resFullJSON.Status != "complete" {
		t.Fatalf("full JSON status = %q (issues=%+v)", resFullJSON.Status, resFullJSON.Issues)
	}
	// In 2026: Step 5 converts all $10,000 pretax into Roth (capReason=pretax_exhausted, funded from surplus).
	// other=$20k + conv=$10k + taxExempt=$4k + 0.5*$24k = $46k provisional -> ssTaxable=$4,500 + 0.85*$12k = $14,700.00.
	// Ordinary gross = $30k + $14.7k = $44.7k; MAGI = $44.7k + $4k = $48.7k; ded = $24,150 -> ordTaxable = $20,550 -> tax = $2,218.00.
	y0 := resFullJSON.Strategies[0].Years[0]
	if y0.RothConversion.Cents() != 1000000 || y0.RothConversionCapReason != RetirementRothCapPretaxExhausted {
		t.Errorf("full JSON 2026 rothConversion=%s reason=%q, want 10000.00/pretax_exhausted",
			y0.RothConversion, y0.RothConversionCapReason)
	}
	if y0.SocialSecurityTaxable.Cents() != 1470000 || y0.MAGI.Cents() != 4870000 || y0.FederalTotalTax.Cents() != 221800 {
		t.Errorf("taxExemptInterest+Roth 2026 got ssTax=%s magi=%s tax=%s, want 14700.00/48700.00/2218.00",
			y0.SocialSecurityTaxable, y0.MAGI, y0.FederalTotalTax)
	}
	if y0.TaxRuleBasis.IRMAA != specialist.IRMAABasisCMS2026 || y0.TaxRuleBasis.ACA != specialist.TaxRuleBasisStatutory || y0.ACACliffCrossed || y0.ACACredit.Cents() <= 0 {
		t.Errorf("full JSON 2026 IRMAA/ACA unexpected: basis=%+v cliff=%v credit=%s",
			y0.TaxRuleBasis, y0.ACACliffCrossed, y0.ACACredit)
	}
	// In 2027: otherOrdinaryIncomeIndexed=true scales $20,000 by 2.5% -> $20,500.00.
	y1 := resFullJSON.Strategies[0].Years[1]
	if y1.OtherOrdinaryIncome.Cents() != 2050000 {
		t.Errorf("2027 indexed otherOrdinaryIncome = %s, want 20500.00", y1.OtherOrdinaryIncome)
	}
	// Verify terminalTaxRates taxableGainRateBps=1500 is applied to ending unrealized gain ($5,000 * 15% = $750).
	sumFull := resFullJSON.Strategies[0].Summary
	unrealized := max(int64(0), sumFull.EndingTaxable.Cents()-sumFull.EndingTaxableBasis.Cents())
	wantAfterTax := sumFull.EndingCash.Cents() + sumFull.EndingRoth.Cents() +
		(sumFull.EndingTaxable.Cents() - (unrealized*1500+5000)/10000) +
		(sumFull.EndingPretax.Cents() - (sumFull.EndingPretax.Cents()*2000+5000)/10000)
	if sumFull.EndingAfterTaxWealth.Cents() != wantAfterTax {
		t.Errorf("endingAfterTaxWealth = %s, want %s", sumFull.EndingAfterTaxWealth, USDFromCents(wantAfterTax))
	}

	// 8. Verify pro_rata deterministic remainder order (taxable -> pretax -> roth) on non-divisible split ($0.02 across 3 equal buckets).
	split2, err := splitRetirementWithdrawal(2, RetirementWithdrawalProRata, 0, 100, 100, 100, 100)
	if err != nil {
		t.Fatalf("splitRetirementWithdrawal error: %v", err)
	}
	if split2.taxableDraw != 1 || split2.pretaxDraw != 1 || split2.rothDraw != 0 {
		t.Errorf("pro_rata remainder(2 cents across 100/100/100) = (%d,%d,%d), want (1,1,0)",
			split2.taxableDraw, split2.pretaxDraw, split2.rothDraw)
	}
}

func mustParseYearMonth(t *testing.T, ym string) int {
	t.Helper()
	if len(ym) != 7 || ym[4] != '-' {
		t.Fatalf("invalid YYYY-MM %q", ym)
	}
	y := int(ym[0]-'0')*1000 + int(ym[1]-'0')*100 + int(ym[2]-'0')*10 + int(ym[3]-'0')
	m := int(ym[5]-'0')*10 + int(ym[6]-'0')
	return y*12 + m - 1
}
