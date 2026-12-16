package planning

import (
	"testing"
)

func TestPaycheckPaceHSACaseA(t *testing.T) {
	limits := mustPaycheckLimits2026(t)

	// Case A from #755: Single (age 38), remainingPayPeriods: 10,
	// HSA self_only, eligibleMonths: 10, ytdEmp: $2,000.00, ytdEr: $500.00,
	// currentEmpPerPaycheck: $100.00.
	// Independent derivation:
	//   baseLimit = floor($4,400.00 * 10 / 12) = floor(4400000 / 12) = $3,666.66
	//   catchupLimit = $0.00 (age 38 < 55)
	//   totalLimit = $3,666.66
	//   projectedTotalEmployee = $2,000.00 + 10 * $100.00 = $3,000.00
	//   projectedTotalEmployer = $500.00
	//   projectedTotalContributions = $3,500.00
	//   allowedEmployeeDeduction = min($3,000.00, max(0, $3,666.66 - $500.00)) = $3,000.00
	//   projectedUnfilledRoom = $3,666.66 - $3,500.00 = $166.66
	//   remainingEmployeeRoom = $3,666.66 - $2,000.00 - $500.00 = $1,166.66
	//   recommendedEmployeePerPaycheck = floor(116666 / 10) = $116.66, rem = 6c.
	req := baseSinglePaycheckRequest()
	req.Earners[0].Age = 38
	req.Earners[0].RemainingPayPeriods = 10
	req.Earners[0].HSA = &PaycheckHSAInput{
		Coverage:                   PaycheckHSACoverageSelfOnly,
		EligibleMonths:             10,
		YTDEmployee:                USDFromCents(200000),
		YTDEmployer:                USDFromCents(50000),
		CurrentEmployeePerPaycheck: USDFromCents(10000),
	}

	ev, err := evaluatePaycheckHSA(req, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(Case A): %v", err)
	}
	if len(ev.earnerResults) != 1 || ev.earnerResults[0] == nil {
		t.Fatalf("Case A earnerResults = %+v, want 1 non-nil result", ev.earnerResults)
	}
	got := ev.earnerResults[0]
	if got.EffectiveCoverage != PaycheckHSACoverageSelfOnly || got.EffectiveMonths != 10 {
		t.Fatalf("Case A effective coverage/months = (%q, %d), want (self_only, 10)", got.EffectiveCoverage, got.EffectiveMonths)
	}
	if got.BaseLimit.Cents() != 366666 || got.CatchupLimit.Cents() != 0 || got.TotalLimit.Cents() != 366666 {
		t.Fatalf("Case A limits = (base=%s, catchup=%s, total=%s), want (3666.66, 0.00, 3666.66)", got.BaseLimit, got.CatchupLimit, got.TotalLimit)
	}
	if got.ProjectedTotalEmployee.Cents() != 300000 || got.ProjectedTotalEmployer.Cents() != 50000 || got.ProjectedTotalContributions.Cents() != 350000 {
		t.Fatalf("Case A projected = (emp=%s, er=%s, total=%s), want (3000.00, 500.00, 3500.00)", got.ProjectedTotalEmployee, got.ProjectedTotalEmployer, got.ProjectedTotalContributions)
	}
	if got.AllowedEmployeeDeduction.Cents() != 300000 {
		t.Fatalf("Case A allowedEmployeeDeduction = %s, want 3000.00", got.AllowedEmployeeDeduction)
	}
	if got.RemainingEmployeeRoom.Cents() != 116666 || got.ProjectedUnfilledRoom.Cents() != 16666 || got.ProjectedExcessContribution.Cents() != 0 {
		t.Fatalf("Case A room/excess = (rem=%s, unfilled=%s, excess=%s), want (1166.66, 166.66, 0.00)", got.RemainingEmployeeRoom, got.ProjectedUnfilledRoom, got.ProjectedExcessContribution)
	}
	if got.RecommendedEmployeePerPaycheck == nil || got.RecommendedEmployeePerPaycheck.Cents() != 11666 || got.RecommendedEmployeeRemainderCents != 6 {
		t.Fatalf("Case A recommended = (%v, rem=%d), want (116.66, 6)", got.RecommendedEmployeePerPaycheck, got.RecommendedEmployeeRemainderCents)
	}
	if ev.household == nil || ev.household.SharedFamilyCapApplied ||
		ev.household.CombinedLimit.Cents() != 366666 ||
		ev.household.CombinedProjectedContributions.Cents() != 350000 ||
		ev.household.CombinedExcessContributions.Cents() != 0 {
		t.Fatalf("Case A household = %+v, want shared=false limit=3666.66 proj=3500.00 excess=0.00", ev.household)
	}
	if len(ev.warnings) != 0 {
		t.Fatalf("Case A unexpected warnings: %+v", ev.warnings)
	}
}

func TestPaycheckPaceHSACaseBMFJSharedFamilyAndSeparateCatchup(t *testing.T) {
	limits := mustPaycheckLimits2026(t)

	// Case B from #755: MFJ 2 earners both family 12 months.
	// Spouse A (age 56): 8 rem periods, ytdEmp $3,000, ytdEr $1,000, currEmp $200.
	//   base $4,375.00 + catchup $1,000.00 = $5,375.00; proj $5,600.00 -> excess $225.00;
	//   allowedEmployeeDeduction = min($4,600, $5,375 - $1,000) = $4,375.00;
	//   remainingEmployeeRoom = $5,375 - $3,000 - $1,000 = $1,375.00 -> $171.87 rem 4c.
	// Spouse B (age 52): 8 rem periods, ytdEmp $2,500, ytdEr $500, currEmp $250.
	//   base $4,375.00 + catchup $0.00 = $4,375.00; proj $5,000.00 -> excess $625.00;
	//   allowedEmployeeDeduction = min($4,500, $4,375 - $500) = $3,875.00;
	//   remainingEmployeeRoom = $4,375 - $2,500 - $500 = $1,375.00 -> $171.87 rem 4c.
	req := PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "married_joint",
		Earners: []PaycheckEarnerInput{
			{
				ID:                                   "spouse-a",
				Age:                                  56,
				RemainingPayPeriods:                  8,
				GrossPerPaycheck:                     USDFromCents(750007),
				YTDGross:                             USDFromCents(12000000),
				YTDFederalWithholding:                USDFromCents(1800000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(120000),
				HSA: &PaycheckHSAInput{
					Coverage:                   PaycheckHSACoverageFamily,
					EligibleMonths:             12,
					YTDEmployee:                USDFromCents(300000),
					YTDEmployer:                USDFromCents(100000),
					CurrentEmployeePerPaycheck: USDFromCents(20000),
				},
			},
			{
				ID:                                   "spouse-b",
				Age:                                  52,
				RemainingPayPeriods:                  8,
				GrossPerPaycheck:                     USDFromCents(750000),
				YTDGross:                             USDFromCents(12000000),
				YTDFederalWithholding:                USDFromCents(1800000),
				CurrentFederalWithholdingPerPaycheck: USDFromCents(120000),
				HSA: &PaycheckHSAInput{
					Coverage:                   PaycheckHSACoverageFamily,
					EligibleMonths:             12,
					YTDEmployee:                USDFromCents(250000),
					YTDEmployer:                USDFromCents(50000),
					CurrentEmployeePerPaycheck: USDFromCents(25000),
				},
			},
		},
	}

	ev, err := evaluatePaycheckHSA(req, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(Case B): %v", err)
	}
	if len(ev.earnerResults) != 2 || ev.earnerResults[0] == nil || ev.earnerResults[1] == nil {
		t.Fatalf("Case B earnerResults = %+v, want 2 non-nil results", ev.earnerResults)
	}

	a := ev.earnerResults[0]
	if a.EffectiveCoverage != PaycheckHSACoverageFamily || a.EffectiveMonths != 12 {
		t.Fatalf("Case B Spouse A effective = (%q, %d), want (family, 12)", a.EffectiveCoverage, a.EffectiveMonths)
	}
	if a.BaseLimit.Cents() != 437500 || a.CatchupLimit.Cents() != 100000 || a.TotalLimit.Cents() != 537500 {
		t.Fatalf("Case B Spouse A limits = (base=%s, catchup=%s, total=%s), want (4375.00, 1000.00, 5375.00)", a.BaseLimit, a.CatchupLimit, a.TotalLimit)
	}
	if a.ProjectedTotalEmployee.Cents() != 460000 || a.ProjectedTotalEmployer.Cents() != 100000 || a.ProjectedTotalContributions.Cents() != 560000 {
		t.Fatalf("Case B Spouse A projected = (emp=%s, er=%s, total=%s), want (4600.00, 1000.00, 5600.00)", a.ProjectedTotalEmployee, a.ProjectedTotalEmployer, a.ProjectedTotalContributions)
	}
	if a.AllowedEmployeeDeduction.Cents() != 437500 {
		t.Fatalf("Case B Spouse A allowedEmployeeDeduction = %s, want 4375.00", a.AllowedEmployeeDeduction)
	}
	if a.RemainingEmployeeRoom.Cents() != 137500 || a.ProjectedUnfilledRoom.Cents() != 0 || a.ProjectedExcessContribution.Cents() != 22500 {
		t.Fatalf("Case B Spouse A room/excess = (rem=%s, unfilled=%s, excess=%s), want (1375.00, 0.00, 225.00)", a.RemainingEmployeeRoom, a.ProjectedUnfilledRoom, a.ProjectedExcessContribution)
	}
	if a.RecommendedEmployeePerPaycheck == nil || a.RecommendedEmployeePerPaycheck.Cents() != 17187 || a.RecommendedEmployeeRemainderCents != 4 {
		t.Fatalf("Case B Spouse A recommended = (%v, rem=%d), want (171.87, 4)", a.RecommendedEmployeePerPaycheck, a.RecommendedEmployeeRemainderCents)
	}

	b := ev.earnerResults[1]
	if b.EffectiveCoverage != PaycheckHSACoverageFamily || b.EffectiveMonths != 12 {
		t.Fatalf("Case B Spouse B effective = (%q, %d), want (family, 12)", b.EffectiveCoverage, b.EffectiveMonths)
	}
	if b.BaseLimit.Cents() != 437500 || b.CatchupLimit.Cents() != 0 || b.TotalLimit.Cents() != 437500 {
		t.Fatalf("Case B Spouse B limits = (base=%s, catchup=%s, total=%s), want (4375.00, 0.00, 4375.00)", b.BaseLimit, b.CatchupLimit, b.TotalLimit)
	}
	if b.ProjectedTotalEmployee.Cents() != 450000 || b.ProjectedTotalEmployer.Cents() != 50000 || b.ProjectedTotalContributions.Cents() != 500000 {
		t.Fatalf("Case B Spouse B projected = (emp=%s, er=%s, total=%s), want (4500.00, 500.00, 5000.00)", b.ProjectedTotalEmployee, b.ProjectedTotalEmployer, b.ProjectedTotalContributions)
	}
	if b.AllowedEmployeeDeduction.Cents() != 387500 {
		t.Fatalf("Case B Spouse B allowedEmployeeDeduction = %s, want 3875.00", b.AllowedEmployeeDeduction)
	}
	if b.RemainingEmployeeRoom.Cents() != 137500 || b.ProjectedUnfilledRoom.Cents() != 0 || b.ProjectedExcessContribution.Cents() != 62500 {
		t.Fatalf("Case B Spouse B room/excess = (rem=%s, unfilled=%s, excess=%s), want (1375.00, 0.00, 625.00)", b.RemainingEmployeeRoom, b.ProjectedUnfilledRoom, b.ProjectedExcessContribution)
	}
	if b.RecommendedEmployeePerPaycheck == nil || b.RecommendedEmployeePerPaycheck.Cents() != 17187 || b.RecommendedEmployeeRemainderCents != 4 {
		t.Fatalf("Case B Spouse B recommended = (%v, rem=%d), want (171.87, 4)", b.RecommendedEmployeePerPaycheck, b.RecommendedEmployeeRemainderCents)
	}

	if ev.household == nil || !ev.household.SharedFamilyCapApplied ||
		ev.household.CombinedLimit.Cents() != 975000 ||
		ev.household.CombinedProjectedContributions.Cents() != 1060000 ||
		ev.household.CombinedExcessContributions.Cents() != 85000 {
		t.Fatalf("Case B household = %+v, want shared=true limit=9750.00 proj=10600.00 excess=850.00", ev.household)
	}

	if len(ev.warnings) != 2 {
		t.Fatalf("Case B warnings count = %d, want 2: %+v", len(ev.warnings), ev.warnings)
	}
	for i, wantEarner := range []string{"spouse-a", "spouse-b"} {
		w := ev.warnings[i]
		if w.Code != PaycheckWarningProjectedHSAExcessContribution || w.Severity != PaycheckWarningSeverityHigh || w.EarnerID != wantEarner {
			t.Fatalf("Case B warnings[%d] = %+v, want (high, %s, %s)", i, w, PaycheckWarningProjectedHSAExcessContribution, wantEarner)
		}
	}
}

func TestPaycheckPaceHSAExplicitFamilyShareAnd24thsMath(t *testing.T) {
	limits := mustPaycheckLimits2026(t)
	usdPtr := func(cents int64) *USD { v := USDFromCents(cents); return &v }

	makeMFJ := func(m0, m1 int, cov0, cov1 string, share *USD) PaycheckPaceRequest {
		return PaycheckPaceRequest{
			TaxYear:                     2026,
			FilingStatus:                "married_joint",
			PrimarySpouseHSAFamilyShare: share,
			Earners: []PaycheckEarnerInput{
				{
					ID:                  "spouse-a",
					Age:                 56,
					RemainingPayPeriods: 8,
					HSA: &PaycheckHSAInput{
						Coverage:       cov0,
						EligibleMonths: m0,
						YTDEmployee:    USDFromCents(300000),
						YTDEmployer:    USDFromCents(100000),
					},
				},
				{
					ID:                  "spouse-b",
					Age:                 52,
					RemainingPayPeriods: 8,
					HSA: &PaycheckHSAInput{
						Coverage:       cov1,
						EligibleMonths: m1,
						YTDEmployee:    USDFromCents(250000),
						YTDEmployer:    USDFromCents(50000),
					},
				},
			},
		}
	}

	// 1. Explicit primarySpouseHsaFamilyShare = $6,000.00 on 12/12 joint family:
	//    Spouse A base $6,000 + catch-up $1,000 = $7,000 (proj $4,000, excess $0, unfilled $3,000)
	//    Spouse B base $2,750 + catch-up $0 = $2,750 (proj $3,000, excess $250)
	//    Household combinedExcessContributions = $250.00 (Spouse A's unfilled room does not mask Spouse B's excess).
	evSplit, err := evaluatePaycheckHSA(makeMFJ(12, 12, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, usdPtr(600000)), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(explicit $6,000 split): %v", err)
	}
	if evSplit.earnerResults[0].BaseLimit.Cents() != 600000 || evSplit.earnerResults[0].TotalLimit.Cents() != 700000 ||
		evSplit.earnerResults[0].ProjectedExcessContribution.Cents() != 0 || evSplit.earnerResults[0].ProjectedUnfilledRoom.Cents() != 300000 {
		t.Fatalf("explicit split Spouse A = %+v", evSplit.earnerResults[0])
	}
	if evSplit.earnerResults[1].BaseLimit.Cents() != 275000 || evSplit.earnerResults[1].TotalLimit.Cents() != 275000 ||
		evSplit.earnerResults[1].ProjectedExcessContribution.Cents() != 25000 {
		t.Fatalf("explicit split Spouse B = %+v", evSplit.earnerResults[1])
	}
	if evSplit.household.CombinedExcessContributions.Cents() != 25000 || evSplit.household.CombinedLimit.Cents() != 975000 {
		t.Fatalf("explicit split household = %+v", evSplit.household)
	}

	// 2. Boundary explicit shares: $0.00 and full $8,750.00.
	evZero, err := evaluatePaycheckHSA(makeMFJ(12, 12, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, usdPtr(0)), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA($0 split): %v", err)
	}
	if evZero.earnerResults[0].BaseLimit.Cents() != 0 || evZero.earnerResults[0].CatchupLimit.Cents() != 100000 ||
		evZero.earnerResults[1].BaseLimit.Cents() != 875000 {
		t.Fatalf("$0 split bases/catchup = (%s/%s, %s), want (0.00/1000.00, 8750.00)",
			evZero.earnerResults[0].BaseLimit, evZero.earnerResults[0].CatchupLimit, evZero.earnerResults[1].BaseLimit)
	}

	evMax, err := evaluatePaycheckHSA(makeMFJ(12, 12, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, usdPtr(875000)), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA($8,750 split): %v", err)
	}
	if evMax.earnerResults[0].BaseLimit.Cents() != 875000 || evMax.earnerResults[1].BaseLimit.Cents() != 0 {
		t.Fatalf("$8,750 split bases = (%s, %s), want (8750.00, 0.00)", evMax.earnerResults[0].BaseLimit, evMax.earnerResults[1].BaseLimit)
	}

	// 3. Uneven effective months (10 vs 7) verifying Form 8889 24ths-of-cents math
	//    matching internal/specialist/spousal_hsa.go:
	//    jointMonths = 7, solo0 = 3, solo1 = 0
	//    shared24 = 2 * 7 * 875000 = 12,250,000 (max share = floor(12250000/24) = $5,104.16)
	//    solo0_24 = 2 * 3 * 875000 = 5,250,000 ($2,187.50)
	//    Default 50/50: first24 = 6,125,000
	//      base0 = (5,250,000 + 6,125,000) / 24 = 473,958 ($4,739.58)
	//      base1 = (0 + 6,125,000) / 24 = 255,208 ($2,552.08)
	//      Spouse A age 56 catch-up = floor(100000 * 10 / 12) = 83,333 ($833.33)
	//      Spouse A total = $5,572.91; Spouse B total = $2,552.08.
	evUneven, err := evaluatePaycheckHSA(makeMFJ(10, 7, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, nil), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(uneven 10/7 default): %v", err)
	}
	if evUneven.earnerResults[0].BaseLimit.Cents() != 473958 ||
		evUneven.earnerResults[0].CatchupLimit.Cents() != 83333 ||
		evUneven.earnerResults[0].TotalLimit.Cents() != 557291 {
		t.Fatalf("uneven 10/7 Spouse A = %+v, want base=4739.58 catchup=833.33 total=5572.91", evUneven.earnerResults[0])
	}
	if evUneven.earnerResults[1].BaseLimit.Cents() != 255208 || evUneven.earnerResults[1].TotalLimit.Cents() != 255208 {
		t.Fatalf("uneven 10/7 Spouse B = %+v, want base=2552.08 total=2552.08", evUneven.earnerResults[1])
	}

	// Symmetric uneven months (7 vs 10) exercising solo1_24 path:
	//   jointMonths = 7, solo0 = 0, solo1 = 3 -> base0 = $2,552.08, base1 = $4,739.58.
	evUnevenRev, err := evaluatePaycheckHSA(makeMFJ(7, 10, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, nil), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(uneven 7/10 default): %v", err)
	}
	if evUnevenRev.earnerResults[0].BaseLimit.Cents() != 255208 || evUnevenRev.earnerResults[1].BaseLimit.Cents() != 473958 {
		t.Fatalf("uneven 7/10 bases = (%s, %s), want (2552.08, 4739.58)",
			evUnevenRev.earnerResults[0].BaseLimit, evUnevenRev.earnerResults[1].BaseLimit)
	}

	// Explicit share at exact floor(shared24/24) = $5,104.16 (510416 cents):
	//   first24 = 510416 * 24 = 12,249,984; remainder shared24 - first24 = 16 -> floor(16/24) = 0
	//   base0 = (5,250,000 + 12,249,984) / 24 = 17,499,984 / 24 = 729,166 ($7,291.66)
	//   base1 = 16 / 24 = 0 ($0.00).
	evUnevenMax, err := evaluatePaycheckHSA(makeMFJ(10, 7, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, usdPtr(510416)), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(uneven 10/7 max share): %v", err)
	}
	if evUnevenMax.earnerResults[0].BaseLimit.Cents() != 729166 || evUnevenMax.earnerResults[1].BaseLimit.Cents() != 0 {
		t.Fatalf("uneven 10/7 max share bases = (%s, %s), want (7291.66, 0.00)",
			evUnevenMax.earnerResults[0].BaseLimit, evUnevenMax.earnerResults[1].BaseLimit)
	}

	// 4. Odd jointMonths = 1 whole-cent floor check:
	//    shared24 = 2 * 1 * 875000 = 1,750,000 -> floor(shared24/24) = 72,916 ($729.16)
	//    default split: 875,000 / 24 = 36,458 ($364.58) each; sum = $729.16.
	evOne, err := evaluatePaycheckHSA(makeMFJ(1, 1, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, nil), limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(1/1 joint): %v", err)
	}
	if evOne.earnerResults[0].BaseLimit.Cents() != 36458 || evOne.earnerResults[1].BaseLimit.Cents() != 36458 {
		t.Fatalf("1/1 joint bases = (%s, %s), want (364.58, 364.58)", evOne.earnerResults[0].BaseLimit, evOne.earnerResults[1].BaseLimit)
	}

	// 5. Validation rejections for primarySpouseHsaFamilyShare with exact RFC 6901 pointer.
	invalidCases := []struct {
		name string
		req  PaycheckPaceRequest
	}{
		{
			name: "exceeds_full_year_shared_cap_by_1_cent",
			req:  makeMFJ(12, 12, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, usdPtr(875001)),
		},
		{
			name: "exceeds_prorated_shared_cap_by_1_cent",
			req:  makeMFJ(10, 7, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, usdPtr(510417)),
		},
		{
			name: "negative_share",
			req:  makeMFJ(12, 12, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, usdPtr(-1)),
		},
		{
			name: "mfj_both_self_only",
			req:  makeMFJ(12, 12, PaycheckHSACoverageSelfOnly, PaycheckHSACoverageSelfOnly, usdPtr(100000)),
		},
		{
			name: "mfj_one_earner_zero_eligible_months",
			req:  makeMFJ(12, 0, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, usdPtr(100000)),
		},
		{
			name: "mfj_one_earner_missing_hsa",
			req: func() PaycheckPaceRequest {
				r := makeMFJ(12, 12, PaycheckHSACoverageFamily, PaycheckHSACoverageFamily, usdPtr(100000))
				r.Earners[1].HSA = nil
				return r
			}(),
		},
		{
			name: "single_filer_non_joint_family",
			req: func() PaycheckPaceRequest {
				r := baseSinglePaycheckRequest()
				r.Earners[0].HSA = &PaycheckHSAInput{Coverage: PaycheckHSACoverageFamily, EligibleMonths: 12}
				r.PrimarySpouseHSAFamilyShare = usdPtr(400000)
				return r
			}(),
		},
		{
			name: "no_earner_has_hsa",
			req: func() PaycheckPaceRequest {
				r := baseSinglePaycheckRequest()
				r.PrimarySpouseHSAFamilyShare = usdPtr(0)
				return r
			}(),
		},
	}
	for _, tc := range invalidCases {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			_, err := evaluatePaycheckHSA(tc.req, limits)
			assertPaycheckInvalidPointer(t, err, "/primarySpouseHsaFamilyShare")
		})
	}
}

func TestPaycheckPaceHSALastMonthRuleAndMFJElevation(t *testing.T) {
	limits := mustPaycheckLimits2026(t)

	// 1. lastMonthRule: true overrides eligibleMonths = 3 -> effectiveMonths = 12
	//    and emits informational warning hsa_last_month_testing_period.
	reqLastMonth := baseSinglePaycheckRequest()
	reqLastMonth.Earners[0].Age = 55
	reqLastMonth.Earners[0].RemainingPayPeriods = 4
	reqLastMonth.Earners[0].HSA = &PaycheckHSAInput{
		Coverage:                   PaycheckHSACoverageSelfOnly,
		EligibleMonths:             3,
		LastMonthRule:              true,
		YTDEmployee:                USDFromCents(100000),
		CurrentEmployeePerPaycheck: USDFromCents(50000),
	}
	evLM, err := evaluatePaycheckHSA(reqLastMonth, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(lastMonthRule): %v", err)
	}
	rLM := evLM.earnerResults[0]
	if rLM.EffectiveMonths != 12 || rLM.BaseLimit.Cents() != 440000 || rLM.CatchupLimit.Cents() != 100000 || rLM.TotalLimit.Cents() != 540000 {
		t.Fatalf("lastMonthRule result = %+v, want effectiveMonths=12 base=4400.00 catchup=1000.00 total=5400.00", rLM)
	}
	if len(evLM.warnings) != 1 ||
		evLM.warnings[0].Code != PaycheckWarningHSALastMonthTestingPeriod ||
		evLM.warnings[0].Severity != PaycheckWarningSeverityInfo ||
		evLM.warnings[0].EarnerID != "primary" {
		t.Fatalf("lastMonthRule warnings = %+v, want single info hsa_last_month_testing_period for primary", evLM.warnings)
	}

	// lastMonthRule: true with eligibleMonths == 0 fails validation at /earners/0/hsa/eligibleMonths.
	reqBadLM := reqLastMonth
	badHSA := *reqLastMonth.Earners[0].HSA
	badHSA.EligibleMonths = 0
	reqBadLM.Earners = []PaycheckEarnerInput{reqLastMonth.Earners[0]}
	reqBadLM.Earners[0].HSA = &badHSA
	if _, err := evaluatePaycheckHSA(reqBadLM, limits); err == nil {
		t.Fatalf("expected error for lastMonthRule with eligibleMonths=0")
	} else {
		assertPaycheckInvalidPointer(t, err, "/earners/0/hsa/eligibleMonths")
	}

	// 2. MFJ family + self_only elevation (both directions) emits hsa_mfj_family_coverage_elevation
	//    with severity warning on the elevated spouse and applies shared family cap.
	for _, tc := range []struct {
		name           string
		cov0, cov1     string
		wantElevatedID string
	}{
		{"primary_family_spouse_self_only", PaycheckHSACoverageFamily, PaycheckHSACoverageSelfOnly, "spouse-b"},
		{"primary_self_only_spouse_family", PaycheckHSACoverageSelfOnly, PaycheckHSACoverageFamily, "spouse-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := PaycheckPaceRequest{
				TaxYear:      2026,
				FilingStatus: "married_joint",
				Earners: []PaycheckEarnerInput{
					{
						ID:                  "spouse-a",
						Age:                 40,
						RemainingPayPeriods: 5,
						HSA:                 &PaycheckHSAInput{Coverage: tc.cov0, EligibleMonths: 12},
					},
					{
						ID:                  "spouse-b",
						Age:                 42,
						RemainingPayPeriods: 5,
						HSA:                 &PaycheckHSAInput{Coverage: tc.cov1, EligibleMonths: 12},
					},
				},
			}
			ev, err := evaluatePaycheckHSA(req, limits)
			if err != nil {
				t.Fatalf("evaluatePaycheckHSA(%s): %v", tc.name, err)
			}
			if !ev.household.SharedFamilyCapApplied {
				t.Fatalf("%s: expected sharedFamilyCapApplied=true", tc.name)
			}
			for i, r := range ev.earnerResults {
				if r.EffectiveCoverage != PaycheckHSACoverageFamily || r.BaseLimit.Cents() != 437500 {
					t.Fatalf("%s earner[%d] = (%q, %s), want (family, 4375.00)", tc.name, i, r.EffectiveCoverage, r.BaseLimit)
				}
			}
			if len(ev.warnings) != 1 ||
				ev.warnings[0].Code != PaycheckWarningHSAMFJFamilyCoverageElevation ||
				ev.warnings[0].Severity != PaycheckWarningSeverityWarning ||
				ev.warnings[0].EarnerID != tc.wantElevatedID {
				t.Fatalf("%s warnings = %+v, want warning hsa_mfj_family_coverage_elevation on %s", tc.name, ev.warnings, tc.wantElevatedID)
			}
		})
	}

	// 3. MFJ two earners both self_only do NOT share a family cap and emit no elevation warning.
	reqBothSelf := PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "married_joint",
		Earners: []PaycheckEarnerInput{
			{
				ID:                  "spouse-a",
				Age:                 40,
				RemainingPayPeriods: 5,
				HSA:                 &PaycheckHSAInput{Coverage: PaycheckHSACoverageSelfOnly, EligibleMonths: 12},
			},
			{
				ID:                  "spouse-b",
				Age:                 55,
				RemainingPayPeriods: 5,
				HSA:                 &PaycheckHSAInput{Coverage: PaycheckHSACoverageSelfOnly, EligibleMonths: 12},
			},
		},
	}
	evBothSelf, err := evaluatePaycheckHSA(reqBothSelf, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(both self_only): %v", err)
	}
	if evBothSelf.household.SharedFamilyCapApplied {
		t.Fatalf("both self_only must have sharedFamilyCapApplied=false")
	}
	if evBothSelf.earnerResults[0].TotalLimit.Cents() != 440000 || evBothSelf.earnerResults[1].TotalLimit.Cents() != 540000 {
		t.Fatalf("both self_only limits = (%s, %s), want (4400.00, 5400.00)",
			evBothSelf.earnerResults[0].TotalLimit, evBothSelf.earnerResults[1].TotalLimit)
	}
	if len(evBothSelf.warnings) != 0 {
		t.Fatalf("both self_only unexpected warnings: %+v", evBothSelf.warnings)
	}

	// 4. Combined MFJ lastMonthRule + self_only elevation + uneven months + deterministic severity ordering:
	//    Spouse A: family, eligibleMonths=3, lastMonthRule=true -> effectiveMonths=12 (info warning)
	//    Spouse B: self_only, eligibleMonths=6, lastMonthRule=false -> effectiveMonths=6, elevated to family (warning)
	//    jointMonths=6, solo0=6, solo1=0:
	//      shared24 = 2 * 6 * 875000 = 10,500,000; first24 = 5,250,000; solo0_24 = 10,500,000
	//      base0 = 15,750,000 / 24 = 656,250 ($6,562.50); base1 = 5,250,000 / 24 = 218,750 ($2,187.50).
	//    Warnings sorted by severity: warning (hsa_mfj_family_coverage_elevation) before info (hsa_last_month_testing_period).
	reqCombined := PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "married_joint",
		Earners: []PaycheckEarnerInput{
			{
				ID:                  "spouse-a",
				Age:                 40,
				RemainingPayPeriods: 4,
				HSA: &PaycheckHSAInput{
					Coverage:       PaycheckHSACoverageFamily,
					EligibleMonths: 3,
					LastMonthRule:  true,
				},
			},
			{
				ID:                  "spouse-b",
				Age:                 42,
				RemainingPayPeriods: 4,
				HSA: &PaycheckHSAInput{
					Coverage:       PaycheckHSACoverageSelfOnly,
					EligibleMonths: 6,
				},
			},
		},
	}
	evCombined, err := evaluatePaycheckHSA(reqCombined, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(combined MFJ lastMonthRule + elevation): %v", err)
	}
	if !evCombined.household.SharedFamilyCapApplied ||
		evCombined.earnerResults[0].EffectiveMonths != 12 || evCombined.earnerResults[0].BaseLimit.Cents() != 656250 ||
		evCombined.earnerResults[1].EffectiveMonths != 6 || evCombined.earnerResults[1].BaseLimit.Cents() != 218750 {
		t.Fatalf("combined MFJ result = (shared=%v, a=%+v, b=%+v)", evCombined.household.SharedFamilyCapApplied, evCombined.earnerResults[0], evCombined.earnerResults[1])
	}
	if len(evCombined.warnings) != 2 ||
		evCombined.warnings[0].Code != PaycheckWarningHSAMFJFamilyCoverageElevation || evCombined.warnings[0].Severity != PaycheckWarningSeverityWarning ||
		evCombined.warnings[1].Code != PaycheckWarningHSALastMonthTestingPeriod || evCombined.warnings[1].Severity != PaycheckWarningSeverityInfo {
		t.Fatalf("combined MFJ warnings = %+v, want [warning:elevation, info:last_month]", evCombined.warnings)
	}
}

func TestPaycheckPaceHSAEmployerSchedulePriorEmployerAndBoundaries(t *testing.T) {
	limits := mustPaycheckLimits2026(t)

	// 1. Scheduled currentEmployerPerPaycheck + priorEmployer HSA contributions
	//    count toward cap and reduce remainingEmployeeRoom & recommendation.
	//    self_only 12 mo ($4,400.00), age 54 (no catch-up), 8 remaining pay periods:
	//      ytdEmp $1,000 + priorEmp $500 + 8*$150 ($1,200) = $2,700.00 projected employee
	//      ytdEr  $400   + priorEr  $300 + 8*$75  ($600)   = $1,300.00 projected employer
	//      projectedTotal = $4,000.00, unfilled = $400.00, excess = $0.00
	//      allowedEmployeeDeduction = min($2,700, $4,400 - $1,300) = $2,700.00
	//      remainingEmployeeRoom = $4,400 - ($1,000 + $500 + $400 + $300 + 8*$75) = $1,600.00
	//      recommendedEmployeePerPaycheck = $1,600.00 / 8 = $200.00, rem = 0.
	req := baseSinglePaycheckRequest()
	req.Earners[0].Age = 54 // exact boundary below age 55 catch-up
	req.Earners[0].RemainingPayPeriods = 8
	req.Earners[0].HSA = &PaycheckHSAInput{
		Coverage:                   PaycheckHSACoverageSelfOnly,
		EligibleMonths:             12,
		YTDEmployee:                USDFromCents(100000),
		YTDEmployer:                USDFromCents(40000),
		CurrentEmployeePerPaycheck: USDFromCents(15000),
		CurrentEmployerPerPaycheck: USDFromCents(7500),
	}
	req.Earners[0].PriorEmployer = &PaycheckPriorEmployerInput{
		YTDHSAEmployee: USDFromCents(50000),
		YTDHSAEmployer: USDFromCents(30000),
	}

	ev, err := evaluatePaycheckHSA(req, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(employer schedule + priorEmployer): %v", err)
	}
	r := ev.earnerResults[0]
	if r.CatchupLimit.Cents() != 0 || r.TotalLimit.Cents() != 440000 {
		t.Fatalf("age 54 limits = (catchup=%s, total=%s), want (0.00, 4400.00)", r.CatchupLimit, r.TotalLimit)
	}
	if r.ProjectedTotalEmployee.Cents() != 270000 || r.ProjectedTotalEmployer.Cents() != 130000 || r.ProjectedTotalContributions.Cents() != 400000 {
		t.Fatalf("projected = (emp=%s, er=%s, total=%s), want (2700.00, 1300.00, 4000.00)",
			r.ProjectedTotalEmployee, r.ProjectedTotalEmployer, r.ProjectedTotalContributions)
	}
	if r.AllowedEmployeeDeduction.Cents() != 270000 || r.RemainingEmployeeRoom.Cents() != 160000 ||
		r.ProjectedUnfilledRoom.Cents() != 40000 || r.ProjectedExcessContribution.Cents() != 0 {
		t.Fatalf("deduction/room/excess = (%s, %s, %s, %s), want (2700.00, 1600.00, 400.00, 0.00)",
			r.AllowedEmployeeDeduction, r.RemainingEmployeeRoom, r.ProjectedUnfilledRoom, r.ProjectedExcessContribution)
	}
	if r.RecommendedEmployeePerPaycheck == nil || r.RecommendedEmployeePerPaycheck.Cents() != 20000 || r.RecommendedEmployeeRemainderCents != 0 {
		t.Fatalf("recommended = (%v, rem=%d), want (200.00, 0)", r.RecommendedEmployeePerPaycheck, r.RecommendedEmployeeRemainderCents)
	}

	// 2. Employer contributions alone exceeding cap -> allowedEmployeeDeduction == $0.00,
	//    remainingEmployeeRoom == $0.00, recommendation == $0.00, excess warning emitted.
	reqOverEr := baseSinglePaycheckRequest()
	reqOverEr.Earners[0].Age = 40
	reqOverEr.Earners[0].RemainingPayPeriods = 4
	reqOverEr.Earners[0].HSA = &PaycheckHSAInput{
		Coverage:                   PaycheckHSACoverageSelfOnly,
		EligibleMonths:             6, // cap = $2,200.00
		YTDEmployee:                USDFromCents(30000),
		YTDEmployer:                USDFromCents(200000),
		CurrentEmployerPerPaycheck: USDFromCents(10000), // +$400 -> $2,400 employer alone
	}
	evOverEr, err := evaluatePaycheckHSA(reqOverEr, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(employer exceeds cap): %v", err)
	}
	rOverEr := evOverEr.earnerResults[0]
	if rOverEr.TotalLimit.Cents() != 220000 || rOverEr.AllowedEmployeeDeduction.Cents() != 0 ||
		rOverEr.RemainingEmployeeRoom.Cents() != 0 || rOverEr.ProjectedExcessContribution.Cents() != 50000 {
		t.Fatalf("employer exceeds cap result = %+v, want limit=2200.00 allowed=0.00 rem=0.00 excess=500.00", rOverEr)
	}
	if rOverEr.RecommendedEmployeePerPaycheck == nil || rOverEr.RecommendedEmployeePerPaycheck.Cents() != 0 || rOverEr.RecommendedEmployeeRemainderCents != 0 {
		t.Fatalf("employer exceeds cap rec = (%v, rem=%d), want (0.00, 0)", rOverEr.RecommendedEmployeePerPaycheck, rOverEr.RecommendedEmployeeRemainderCents)
	}
	if !hasPaycheckWarningCode(evOverEr.warnings, PaycheckWarningProjectedHSAExcessContribution) {
		t.Fatalf("expected projected_hsa_excess_contribution warning: %+v", evOverEr.warnings)
	}

	// 3. remainingPayPeriods == 0 yields nil recommendedEmployeePerPaycheck and 0 remainder,
	//    while preserving remainingEmployeeRoom.
	reqZeroRem := baseSinglePaycheckRequest()
	reqZeroRem.Earners[0].Age = 55
	reqZeroRem.Earners[0].RemainingPayPeriods = 0
	reqZeroRem.Earners[0].HSA = &PaycheckHSAInput{
		Coverage:                   PaycheckHSACoverageSelfOnly,
		EligibleMonths:             10, // base $3,666.66 + catchup $833.33 = $4,499.99
		YTDEmployee:                USDFromCents(200000),
		YTDEmployer:                USDFromCents(50000),
		CurrentEmployeePerPaycheck: USDFromCents(50000), // 0 remaining periods -> ignored
		CurrentEmployerPerPaycheck: USDFromCents(25000), // 0 remaining periods -> ignored
	}
	evZeroRem, err := evaluatePaycheckHSA(reqZeroRem, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(remainingPayPeriods == 0): %v", err)
	}
	rZeroRem := evZeroRem.earnerResults[0]
	if rZeroRem.BaseLimit.Cents() != 366666 || rZeroRem.CatchupLimit.Cents() != 83333 || rZeroRem.TotalLimit.Cents() != 449999 {
		t.Fatalf("zero remaining age-55 10mo limits = (%s, %s, %s), want (3666.66, 833.33, 4499.99)",
			rZeroRem.BaseLimit, rZeroRem.CatchupLimit, rZeroRem.TotalLimit)
	}
	if rZeroRem.ProjectedTotalContributions.Cents() != 250000 || rZeroRem.RemainingEmployeeRoom.Cents() != 199999 {
		t.Fatalf("zero remaining proj/room = (%s, %s), want (2500.00, 1999.99)",
			rZeroRem.ProjectedTotalContributions, rZeroRem.RemainingEmployeeRoom)
	}
	if rZeroRem.RecommendedEmployeePerPaycheck != nil || rZeroRem.RecommendedEmployeeRemainderCents != 0 {
		t.Fatalf("zero remaining rec = (%v, %d), want (nil, 0)",
			rZeroRem.RecommendedEmployeePerPaycheck, rZeroRem.RecommendedEmployeeRemainderCents)
	}

	// 4. eligibleMonths == 0 gives $0.00 cap even for age >= 55; any contribution is excess.
	reqZeroMo := baseSinglePaycheckRequest()
	reqZeroMo.Earners[0].Age = 60
	reqZeroMo.Earners[0].RemainingPayPeriods = 2
	reqZeroMo.Earners[0].HSA = &PaycheckHSAInput{
		Coverage:       PaycheckHSACoverageFamily,
		EligibleMonths: 0,
		YTDEmployee:    USDFromCents(25000),
	}
	evZeroMo, err := evaluatePaycheckHSA(reqZeroMo, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(eligibleMonths == 0): %v", err)
	}
	if evZeroMo.earnerResults[0].TotalLimit.Cents() != 0 ||
		evZeroMo.earnerResults[0].ProjectedExcessContribution.Cents() != 25000 ||
		evZeroMo.earnerResults[0].AllowedEmployeeDeduction.Cents() != 0 {
		t.Fatalf("eligibleMonths == 0 result = %+v", evZeroMo.earnerResults[0])
	}

	// 5. No earner with HSA -> household == nil, earnerResults all nil, no warnings.
	reqNoHSA := baseSinglePaycheckRequest()
	evNoHSA, err := evaluatePaycheckHSA(reqNoHSA, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(no HSA): %v", err)
	}
	if evNoHSA.household != nil || len(evNoHSA.earnerResults) != 1 || evNoHSA.earnerResults[0] != nil || len(evNoHSA.warnings) != 0 {
		t.Fatalf("no HSA eval = %+v, want nil household and nil earner result", evNoHSA)
	}

	// 6. MFJ two earners where only one earner has HSA -> sharedFamilyCapApplied: false.
	reqOneHSA := PaycheckPaceRequest{
		TaxYear:      2026,
		FilingStatus: "married_joint",
		Earners: []PaycheckEarnerInput{
			{
				ID:                  "spouse-a",
				Age:                 45,
				RemainingPayPeriods: 5,
				HSA:                 &PaycheckHSAInput{Coverage: PaycheckHSACoverageFamily, EligibleMonths: 12},
			},
			{
				ID:                  "spouse-b",
				Age:                 44,
				RemainingPayPeriods: 5,
			},
		},
	}
	evOneHSA, err := evaluatePaycheckHSA(reqOneHSA, limits)
	if err != nil {
		t.Fatalf("evaluatePaycheckHSA(MFJ one HSA): %v", err)
	}
	if evOneHSA.household == nil || evOneHSA.household.SharedFamilyCapApplied ||
		evOneHSA.earnerResults[0] == nil || evOneHSA.earnerResults[0].TotalLimit.Cents() != 875000 ||
		evOneHSA.earnerResults[1] != nil {
		t.Fatalf("MFJ one HSA eval = (household=%+v, earners=%+v)", evOneHSA.household, evOneHSA.earnerResults)
	}
}
