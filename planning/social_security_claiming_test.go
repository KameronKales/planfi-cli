package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	p "github.com/KameronKales/planfi-cli/planning"
)

func claimingPIA(c int64) *p.USD { v := p.USDFromCents(c); return &v }
func claimingHousehold() p.SocialSecurityClaimingRequest {
	return p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
		{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(300000), DeathMonth: "2044-01"},
		{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(100000), DeathMonth: "2055-01"},
	}}
}
func compareClaiming(t *testing.T, req p.SocialSecurityClaimingRequest) p.SocialSecurityClaimingResult {
	t.Helper()
	res, err := p.CompareSocialSecurityClaiming(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}
func TestSocialSecurityClaimingGolden(t *testing.T) {
	req := claimingHousehold()
	res := compareClaiming(t, req)
	if len(res.Pairs) != 81 || res.ValuationMonth != "2026-01" || res.BestPair == nil || *res.BestPair != (p.SocialSecurityClaimPair{AAgeMonths: 840, BAgeMonths: 792}) {
		t.Fatalf("unexpected grid or winner %v", res.BestPair)
	}
	for _, tc := range []struct {
		a, b                         int
		own, excess, widow, lifetime int64
	}{
		{62, 62, 700, 325, 2475, 1001700}, {67, 67, 1000, 500, 3000, 1098000}, {70, 62, 700, 500, 3720, 1148640}, {70, 66, 933, 500, 3719, 1154052}, {70, 67, 1000, 500, 3720, 1153440}, {70, 70, 1240, 260, 3720, 1117440},
	} {
		row := res.Pairs[(tc.a-62)*9+tc.b-62]
		periods := row.Periods
		living := periods[len(periods)-2].Recipients[1]
		if row.AAgeMonths != tc.a*12 || row.BAgeMonths != tc.b*12 || living.Own.Cents() != tc.own*100 || living.SpousalExcess.Cents() != tc.excess*100 || periods[len(periods)-1].Recipients[1].Total.Cents() != tc.widow*100 || row.LifetimeBenefits.Cents() != tc.lifetime*100 || *row.PresentValue != *row.LifetimeBenefits {
			t.Fatalf("%d/%d row %+v", tc.a, tc.b, row)
		}
	}
	req.ClaimPairs = []p.SocialSecurityClaimPair{{AAgeMonths: 840, BAgeMonths: 744}}
	req.Spouses[1].DeathMonth = "2055-02"
	row := compareClaiming(t, req).Pairs[0]
	if row.LifetimeBenefits.Cents() != (1148640+3720)*100 || row.Periods[1].StartMonth != "2034-01" || row.Periods[1].EndMonth != "2044-01" || row.Periods[2].Recipients[0].Total.Cents() != 0 {
		t.Fatal(row)
	}
}

func TestSocialSecurityClaimingOneEarnerCouple(t *testing.T) {
	req := claimingHousehold()
	req.Spouses[1].MonthlyPIA = claimingPIA(0)

	// Full 81-pair grid selects 70/62 ($1,117,440.00; ties with 70/63..70/70, earliest B wins).
	res := compareClaiming(t, req)
	if res.Status != "complete" || len(res.Pairs) != 81 || res.ValuationMonth != "2026-01" ||
		res.BestPair == nil || *res.BestPair != (p.SocialSecurityClaimPair{AAgeMonths: 840, BAgeMonths: 744}) {
		t.Fatalf("unexpected one-earner grid or winner: status=%s pairs=%d best=%+v", res.Status, len(res.Pairs), res.BestPair)
	}

	// Hand-verified $3,000 / $0.00 couple cases:
	// 62/62: 216 × ($2,100 + $975) + 132 × $2,475 = $664,200 + $326,700 = $990,900.
	// 62/64: 24 × $2,100 + 192 × ($2,100 + $1,125) + 132 × $2,475 = $50,400 + $619,200 + $326,700 = $996,300.
	// 62/63: 12 × $2,100 + 204 × ($2,100 + $1,050) + 132 × $2,475 = $25,200 + $642,600 + $326,700 = $994,500.
	// 67/67: 156 × ($3,000 + $1,500) + 132 × $3,000 = $702,000 + $396,000 = $1,098,000.
	// 70/62: 96 × $0 (gated on A's claim) + 120 × ($3,720 + $1,500) + 132 × $3,720 = $626,400 + $491,040 = $1,117,440.
	// 70/67: 96 × $0 + 120 × ($3,720 + $1,500) + 132 × $3,720 = $1,117,440.
	for _, tc := range []struct {
		a, b                     int
		spousal, widow, lifetime int64
	}{
		{62, 62, 975, 2475, 990900},
		{62, 63, 1050, 2475, 994500},
		{62, 64, 1125, 2475, 996300},
		{67, 67, 1500, 3000, 1098000},
		{70, 62, 1500, 3720, 1117440},
		{70, 67, 1500, 3720, 1117440},
	} {
		row := res.Pairs[(tc.a-62)*9+tc.b-62]
		periods := row.Periods
		livingB := periods[len(periods)-2].Recipients[1]
		widowB := periods[len(periods)-1].Recipients[1]
		if livingB.Own.Cents() != 0 || livingB.SpousalExcess.Cents() != tc.spousal*100 || livingB.Total.Cents() != tc.spousal*100 ||
			widowB.Own.Cents() != 0 || widowB.SpousalExcess.Cents() != 0 || widowB.SurvivorExcess.Cents() != tc.widow*100 || widowB.Total.Cents() != tc.widow*100 ||
			row.LifetimeBenefits.Cents() != tc.lifetime*100 || *row.PresentValue != *row.LifetimeBenefits {
			t.Fatalf("%d/%d: got %+v", tc.a, tc.b, row)
		}
	}

	// Verify gating on 70/62: B receives $0.00 before A claims in 2034-01.
	row7062 := res.Pairs[(70-62)*9+(62-62)]
	if len(row7062.Periods) != 3 || row7062.Periods[0].StartMonth != "2026-01" || row7062.Periods[0].EndMonth != "2034-01" ||
		row7062.Periods[0].Recipients[0].Total.Cents() != 0 || row7062.Periods[0].Recipients[1].Total.Cents() != 0 ||
		row7062.Periods[1].StartMonth != "2034-01" {
		t.Fatalf("70/62 gating period mismatch: %+v", row7062.Periods)
	}

	// Symmetry when spouse A has $0.00 PIA and spouse B has $3,000.00 PIA.
	rev := req
	rev.Spouses = []p.SocialSecurityClaimingSpouse{req.Spouses[1], req.Spouses[0]}
	rev.ClaimPairs = []p.SocialSecurityClaimPair{{AAgeMonths: 744, BAgeMonths: 840}}
	revRes := compareClaiming(t, rev)
	if revRes.Pairs[0].LifetimeBenefits.Cents() != 111744000 ||
		revRes.Pairs[0].Periods[1].Recipients[0].SpousalExcess.Cents() != 150000 ||
		revRes.Pairs[0].Periods[2].Recipients[0].SurvivorExcess.Cents() != 372000 {
		t.Fatalf("reversed one-earner mismatch: %+v", revRes.Pairs[0])
	}

	// Younger $0-PIA spouse (4 years younger): at 70/62, A claims in 2034-01 when B is 66 (12m early).
	// Spousal = $1,500 × (1 − 12/144) = $1,375.00.
	ageGap := req
	ageGap.Spouses = []p.SocialSecurityClaimingSpouse{req.Spouses[0], {BirthDate: "1968-01-02", MonthlyPIA: claimingPIA(0), DeathMonth: "2055-01"}}
	ageGap.ClaimPairs = []p.SocialSecurityClaimPair{{AAgeMonths: 840, BAgeMonths: 744}}
	gapRow := compareClaiming(t, ageGap).Pairs[0]
	if gapRow.Periods[1].StartMonth != "2034-01" || gapRow.Periods[1].Recipients[1].SpousalExcess.Cents() != 137500 || gapRow.Periods[2].Recipients[1].SurvivorExcess.Cents() != 372000 {
		t.Fatalf("age-gap one-earner mismatch: %+v", gapRow.Periods)
	}

	// $0-PIA spouse dies first while insured earner is below survivor FRA: no survivor benefit on $0 record.
	earlyZeroDeath := p.SocialSecurityClaimingRequest{
		Spouses: []p.SocialSecurityClaimingSpouse{
			{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(300000), DeathMonth: "2044-01"},
			{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(0), DeathMonth: "2030-01"},
		},
		ClaimPairs: []p.SocialSecurityClaimPair{{AAgeMonths: 744, BAgeMonths: 744}},
	}
	earlyRow := compareClaiming(t, earlyZeroDeath).Pairs[0]
	// 48 months × ($2,100 + $975) + 168 months × $2,100 = $147,600 + $352,800 = $500,400.
	if earlyRow.Status != "complete" || earlyRow.LifetimeBenefits.Cents() != 50040000 {
		t.Fatalf("early $0-PIA death mismatch: %+v", earlyRow)
	}

	// Both $0.00 PIAs still return unsupported with no_own_record.
	bothZero := req
	bothZero.Spouses = []p.SocialSecurityClaimingSpouse{
		{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(0), DeathMonth: "2044-01"},
		{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(0), DeathMonth: "2055-01"},
	}
	bothZero.ClaimPairs = []p.SocialSecurityClaimPair{{AAgeMonths: 804, BAgeMonths: 804}}
	zeroRes := compareClaiming(t, bothZero)
	if zeroRes.Status != "unsupported" || zeroRes.BestPair != nil || zeroRes.ForecastInputs != nil ||
		len(zeroRes.Pairs[0].Reasons) != 2 || zeroRes.Pairs[0].Reasons[0].Code != "no_own_record" || zeroRes.Pairs[0].Reasons[1].Code != "no_own_record" {
		t.Fatalf("expected both-$0 no_own_record, got %+v", zeroRes)
	}
}

func TestSocialSecurityClaimingSingleWorker(t *testing.T) {
	// Single worker born 1964-01-02, PIA $3,000, death 2044-01 (age 80).
	req := p.SocialSecurityClaimingRequest{
		Spouses: []p.SocialSecurityClaimingSpouse{
			{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(300000), DeathMonth: "2044-01"},
		},
	}
	res := compareClaiming(t, req)
	if res.Status != "complete" || res.ValuationMonth != "2026-01" || len(res.Pairs) != 9 ||
		res.BestPair == nil || *res.BestPair != (p.SocialSecurityClaimPair{AAgeMonths: 792}) {
		t.Fatalf("unexpected single-worker grid or winner: status=%s pairs=%d best=%+v", res.Status, len(res.Pairs), res.BestPair)
	}
	// Hand-verified ages 62, 66, 67, 70:
	// 62: 216 × $2,100 = $453,600
	// 66: 168 × $2,800 = $470,400 (winner for death at 80)
	// 67: 156 × $3,000 = $468,000
	// 70: 120 × $3,720 = $446,400
	for _, tc := range []struct {
		age           int
		monthly, life int64
		claimMonth    string
	}{
		{62, 2100, 453600, "2026-01"},
		{66, 2800, 470400, "2030-01"},
		{67, 3000, 468000, "2031-01"},
		{70, 3720, 446400, "2034-01"},
	} {
		row := res.Pairs[tc.age-62]
		last := row.Periods[len(row.Periods)-1]
		if row.AAgeMonths != tc.age*12 || row.BAgeMonths != 0 || row.AClaimMonth != tc.claimMonth || row.BClaimMonth != "" ||
			len(last.Recipients) != 1 || last.Recipients[0].Own.Cents() != tc.monthly*100 ||
			last.Recipients[0].SpousalExcess.Cents() != 0 || last.Recipients[0].SurvivorExcess.Cents() != 0 ||
			last.Recipients[0].Total.Cents() != tc.monthly*100 || row.LifetimeBenefits.Cents() != tc.life*100 {
			t.Fatalf("age %d: %+v", tc.age, row)
		}
	}

	// Verify wire JSON omits bAgeMonths and bClaimMonth for single worker.
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"bAgeMonths"`) || strings.Contains(string(raw), `"bClaimMonth"`) {
		t.Fatalf("single-worker JSON should omit bAgeMonths and bClaimMonth: %s", raw)
	}

	// Longevity to 91 (2055-01): age 70 wins ($937,440 = 252 × $3,720).
	longReq := req
	longReq.Spouses = []p.SocialSecurityClaimingSpouse{{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(300000), DeathMonth: "2055-01"}}
	longRes := compareClaiming(t, longReq)
	if longRes.BestPair == nil || longRes.BestPair.AAgeMonths != 840 || longRes.Pairs[8].LifetimeBenefits.Cents() != 93744000 {
		t.Fatalf("single-worker longevity 91 mismatch: best=%+v row70=%+v", longRes.BestPair, longRes.Pairs[8])
	}

	// Short longevity (death at age 68, 2032-01): ages 68-70 complete with $0.00 and age 62 wins ($151,200).
	shortReq := req
	shortReq.Spouses = []p.SocialSecurityClaimingSpouse{{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(300000), DeathMonth: "2032-01"}}
	shortRes := compareClaiming(t, shortReq)
	if shortRes.Status != "complete" || shortRes.BestPair == nil || shortRes.BestPair.AAgeMonths != 744 ||
		shortRes.Pairs[0].LifetimeBenefits.Cents() != 15120000 || shortRes.Pairs[8].LifetimeBenefits.Cents() != 0 {
		t.Fatalf("single-worker short longevity mismatch: %+v", shortRes)
	}

	// Death on/before age 62 eligibility returns unsupported with death_before_claim.
	earlyDeath := req
	earlyDeath.Spouses = []p.SocialSecurityClaimingSpouse{{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(300000), DeathMonth: "2026-01"}}
	earlyRes := compareClaiming(t, earlyDeath)
	if earlyRes.Status != "unsupported" || earlyRes.BestPair != nil || earlyRes.Pairs[0].Reasons[0].Code != "death_before_claim" {
		t.Fatalf("expected death_before_claim, got %+v", earlyRes)
	}

	// Single worker with $0.00 PIA returns unsupported with no_own_record.
	zeroSingle := req
	zeroSingle.Spouses = []p.SocialSecurityClaimingSpouse{{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(0), DeathMonth: "2044-01"}}
	zeroRes := compareClaiming(t, zeroSingle)
	if zeroRes.Status != "unsupported" || zeroRes.BestPair != nil || zeroRes.Pairs[0].Reasons[0].Code != "no_own_record" {
		t.Fatalf("expected single-worker no_own_record, got %+v", zeroRes)
	}
}

func TestHouseholdCompareSocialSecurityClaimingOneEarnerAndSingle(t *testing.T) {
	ctx := t.Context()
	h, err := p.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. Saved one-earner married couple ($3,000 / $0.00) matches inline byte-for-byte.
	oneEarnerPlan := claimingPlan(t)
	oneEarnerPlan.SocialSecurity[1].MonthlyAmount = p.USDFromCents(0)
	if _, err := h.CreateScenario(ctx, "one-earner", oneEarnerPlan); err != nil {
		t.Fatal(err)
	}
	inlineOne := claimingHousehold()
	inlineOne.Spouses[1].MonthlyPIA = claimingPIA(0)
	inlineOne.ClaimPairs = []p.SocialSecurityClaimPair{{AAgeMonths: 744, BAgeMonths: 744}, {AAgeMonths: 840, BAgeMonths: 744}}
	wantOne := compareClaiming(t, inlineOne)
	gotOne, err := h.CompareSocialSecurityClaiming(ctx, p.SocialSecurityClaimingRequest{Scenario: "one-earner", ClaimPairs: inlineOne.ClaimPairs})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotOne, wantOne) {
		t.Fatalf("saved one-earner differs from inline:\ngot:  %+v\nwant: %+v", gotOne, wantOne)
	}

	// 2. Saved single-worker scenario ($3,000) matches inline byte-for-byte.
	singlePlan := claimingPlan(t)
	singlePlan.HouseholdRMD.FilingStatus = p.FilingStatusSingle
	singlePlan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates = []string{"1964-01-02"}
	singlePlan.Earners = singlePlan.Earners[:1]
	singlePlan.SocialSecurity = singlePlan.SocialSecurity[:1]
	singlePlan.LifeEvents = singlePlan.LifeEvents[:1]
	if _, err := h.CreateScenario(ctx, "single-worker", singlePlan); err != nil {
		t.Fatal(err)
	}
	inlineSingle := p.SocialSecurityClaimingRequest{
		Spouses: []p.SocialSecurityClaimingSpouse{
			{BirthDate: "1964-01-02", MonthlyPIA: claimingPIA(300000), DeathMonth: "2044-01"},
		},
		ClaimPairs: []p.SocialSecurityClaimPair{{AAgeMonths: 744}, {AAgeMonths: 804}, {AAgeMonths: 840}},
	}
	wantSingle := compareClaiming(t, inlineSingle)
	gotSingle, err := h.CompareSocialSecurityClaiming(ctx, p.SocialSecurityClaimingRequest{Scenario: "single-worker", ClaimPairs: inlineSingle.ClaimPairs})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotSingle, wantSingle) {
		t.Fatalf("saved single-worker differs from inline:\ngot:  %+v\nwant: %+v", gotSingle, wantSingle)
	}
}

func TestHouseholdCompareSocialSecurityClaiming(t *testing.T) {
	ctx := t.Context()
	inlineReq := claimingHousehold()
	inlineReq.ClaimPairs = []p.SocialSecurityClaimPair{{AAgeMonths: 840, BAgeMonths: 744}}
	inlineRes, err := p.CompareSocialSecurityClaiming(ctx, inlineReq)
	if err != nil || inlineRes.Status != "complete" {
		t.Fatalf("inline CompareSocialSecurityClaiming failed: %+v (%v)", inlineRes, err)
	}

	plan := claimingPlan(t)

	h, err := p.WithStore(memory.New())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer h.Close()
	if _, err := h.CreateScenario(ctx, "baseline", plan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}

	savedRes, err := h.CompareSocialSecurityClaiming(ctx, p.SocialSecurityClaimingRequest{
		Scenario:   "baseline",
		ClaimPairs: inlineReq.ClaimPairs,
	})
	if err != nil {
		t.Fatalf("Household.CompareSocialSecurityClaiming failed: %v", err)
	}
	if !reflect.DeepEqual(savedRes, inlineRes) {
		t.Fatalf("saved scenario result differs from inline:\nsaved:  %+v\ninline: %+v", savedRes, inlineRes)
	}

	// JSON Marshal -> Unmarshal round-trip for Scenario-only request.
	scenReq := p.SocialSecurityClaimingRequest{Scenario: "baseline", ClaimPairs: inlineReq.ClaimPairs}
	wireBytes, err := json.Marshal(scenReq)
	if err != nil {
		t.Fatalf("Marshal Scenario-only request: %v", err)
	}
	var rt p.SocialSecurityClaimingRequest
	if err := json.Unmarshal(wireBytes, &rt); err != nil || rt.Scenario != "baseline" {
		t.Fatalf("Unmarshal Scenario-only request (%s): %+v (%v)", wireBytes, rt, err)
	}

	// Reject mutual exclusivity, whitespace scenario, missing scenario, and standalone scenario.
	if _, err := h.CompareSocialSecurityClaiming(ctx, p.SocialSecurityClaimingRequest{
		Scenario: "baseline", Spouses: inlineReq.Spouses,
	}); err == nil {
		t.Fatal("expected error when both scenario and spouses provided")
	}
	if _, err := h.CompareSocialSecurityClaiming(ctx, p.SocialSecurityClaimingRequest{
		Scenario: "   ", Spouses: inlineReq.Spouses,
	}); err == nil {
		t.Fatal("expected error for whitespace scenario")
	}
	if _, err := h.CompareSocialSecurityClaiming(ctx, p.SocialSecurityClaimingRequest{
		Scenario: "missing",
	}); !errors.Is(err, p.ErrScenarioNotFound) {
		t.Fatalf("expected ErrScenarioNotFound, got %v", err)
	}
	if _, err := p.CompareSocialSecurityClaiming(ctx, p.SocialSecurityClaimingRequest{
		Scenario: "baseline",
	}); err == nil {
		t.Fatal("expected error for standalone CompareSocialSecurityClaiming with scenario")
	}
}

func claimingPlan(t *testing.T) p.Plan {
	t.Helper()
	plan := loadExamplePlan(t, "baseline-income-tax.json")
	plan.HouseholdRMD.FirstCalendarYear = 2026
	plan.HouseholdRMD.FilingStatus = p.FilingStatusMarriedJoint
	plan.HouseholdRMD.SeniorDeductions = &p.SeniorDeductions{
		TaxpayerBirthDates: []string{"1964-01-02", "1964-01-02"},
	}
	nameA, nameB := "A", "B"
	age62 := 62.0
	zero := p.USDFromCents(0)
	notWorking := p.EarnersWorkStatusKindNotWorking
	plan.Earners = []p.Earner{
		{Name: &nameA, Age: age62, RetirementAge: &age62, AnnualSalary: &zero, WorkStatus: &notWorking},
		{Name: &nameB, Age: age62, RetirementAge: &age62, AnnualSalary: &zero, WorkStatus: &notWorking},
	}
	e0, e1 := p.Integer(0), p.Integer(1)
	plan.SocialSecurity = []p.SocialSecurity{
		{EarnerIndex: &e0, StartAge: 67, MonthlyAmount: p.USDFromCents(300000)},
		{EarnerIndex: &e1, StartAge: 67, MonthlyAmount: p.USDFromCents(100000)},
	}
	// 2026-01 + 18 years = 2044-01; 2026-01 + 29 years = 2055-01.
	plan.LifeEvents = []p.LifeEvent{
		{Type: p.LifeEventsTypeKindEarnerDeath, EarnerIndex: 0, Year: 18},
		{Type: p.LifeEventsTypeKindEarnerDeath, EarnerIndex: 1, Year: 29},
	}
	return plan
}

func TestSavedClaimingTransitionalFRA(t *testing.T) {
	ctx := t.Context()
	plan := claimingPlan(t)
	// January 1 uses the previous birth cohort. The 1957 FRA is 66 years, 6 months.
	plan.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates[0] = "1958-01-01"
	plan.Earners[0].Age = 68
	plan.LifeEvents[0].Year = 18 + 1./12
	plan.SocialSecurity[0].StartAge = 66.5
	plan.SocialSecurity[0], plan.SocialSecurity[1] = plan.SocialSecurity[1], plan.SocialSecurity[0]
	h, err := p.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.CreateScenario(ctx, "transition", plan); err != nil {
		t.Fatal(err)
	}
	pair := []p.SocialSecurityClaimPair{{AAgeMonths: 798, BAgeMonths: 804}}
	got, err := h.CompareSocialSecurityClaiming(ctx, p.SocialSecurityClaimingRequest{Scenario: "transition", ClaimPairs: pair})
	if err != nil {
		t.Fatal(err)
	}
	inline := claimingHousehold()
	inline.Spouses[0].BirthDate = "1958-01-01"
	inline.Spouses[0].DeathMonth = "2044-02"
	inline.ClaimPairs = pair
	if !reflect.DeepEqual(got, compareClaiming(t, inline)) {
		t.Fatal("reordered saved benefits differ from inline")
	}
	row := got.Pairs[0]
	if row.AClaimMonth != "2024-06" || len(row.Periods) < 2 || row.Periods[1].StartMonth != "2024-06" || row.Periods[1].Recipients[0].Own.Cents() != 300000 {
		t.Fatalf("expected $3,000 own benefit in June 2024, got %+v", row)
	}
}

func TestSavedClaimingInvalidScenario(t *testing.T) {
	h, err := p.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	for _, tc := range []struct {
		name    string
		change  func(*p.Plan)
		message string
	}{
		{"early", func(plan *p.Plan) { plan.SocialSecurity[0].StartAge = 62 }, "socialSecurity[0]"},
		{"delayed", func(plan *p.Plan) { plan.SocialSecurity[1].StartAge = 70 }, "socialSecurity[1]"},
		{"early-claim", func(plan *p.Plan) { plan.SocialSecurity[0].ClaimAge = new(62.) }, "socialSecurity[0]"},
		{"mismatched-fra", func(plan *p.Plan) { plan.SocialSecurity[0].FRA = new(66.) }, "socialSecurity[0].fra"},
		{"positive-aime", func(plan *p.Plan) { plan.SocialSecurity[0].AIME = claimingPIA(500000) }, "fixed monthlyAmount"},
		{"missing-award", func(plan *p.Plan) { plan.SocialSecurity = plan.SocialSecurity[:1] }, "socialSecurity"},
		{"reversed-names", func(plan *p.Plan) {
			plan.SocialSecurity[0].EarnerIndex = nil
			plan.SocialSecurity[0].Name = plan.Earners[1].Name
		}, "explicit earnerIndex"},
		{"reversed-spouse-flag", func(plan *p.Plan) {
			plan.SocialSecurity[0].EarnerIndex = nil
			plan.SocialSecurity[0].IsSpouse = new(true)
		}, "explicit earnerIndex"},
		{"fractional-month", func(plan *p.Plan) { plan.LifeEvents[0].Year = 18.01 }, "whole month"},
		{"duplicate-owner", func(plan *p.Plan) { plan.SocialSecurity[1].EarnerIndex = new(p.Integer(0)) }, "earner 0"},
		{"third-owner", func(plan *p.Plan) {
			plan.Earners = append(plan.Earners, plan.Earners[0])
			plan.SocialSecurity = append(plan.SocialSecurity, p.SocialSecurity{StartAge: 67, EarnerIndex: new(p.Integer(2))})
		}, "socialSecurity"},
		{"fractional-death-index", func(plan *p.Plan) {
			plan.LifeEvents = append(plan.LifeEvents, p.LifeEvent{Type: p.LifeEventsTypeKindEarnerDeath, EarnerIndex: 0.5, Year: 5})
		}, "lifeEvents[2].earnerIndex"},
		{"out-of-range-death-index", func(plan *p.Plan) {
			plan.LifeEvents = append(plan.LifeEvents, p.LifeEvent{Type: p.LifeEventsTypeKindEarnerDeath, EarnerIndex: 2, Year: 5})
		}, "lifeEvents[2].earnerIndex"},
		{"duplicate-death", func(plan *p.Plan) { plan.LifeEvents = append(plan.LifeEvents, plan.LifeEvents[0]) }, "multiple earner_death"},
		{"missing-death", func(plan *p.Plan) { plan.LifeEvents = plan.LifeEvents[:1] }, "earner_death"},
		{"missing-births", func(plan *p.Plan) { plan.HouseholdRMD.SeniorDeductions = nil }, "taxpayerBirthDates"},
		{"non-dime", func(plan *p.Plan) { plan.SocialSecurity[0].MonthlyAmount = p.USDFromCents(12345) }, "whole dimes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := claimingPlan(t)
			tc.change(&plan)
			if _, err := h.CreateScenario(t.Context(), tc.name, plan); err != nil {
				t.Fatal(err)
			}
			_, err := h.CompareSocialSecurityClaiming(t.Context(), p.SocialSecurityClaimingRequest{Scenario: tc.name})
			if ptr, _ := p.InputPointer(err); ptr != "/scenario" || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected /scenario mentioning %q, got %q, %v", tc.message, ptr, err)
			}
		})
	}
}
