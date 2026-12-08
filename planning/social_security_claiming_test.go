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
