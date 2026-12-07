package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	p "github.com/KameronKales/planfi-cli/planning"
	"path/filepath"
	"testing"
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

	h, err := p.Open(ctx, filepath.Join(t.TempDir(), "ss.db"))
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
	inlineJSON, _ := json.Marshal(inlineRes)
	savedJSON, _ := json.Marshal(savedRes)
	if string(inlineJSON) != string(savedJSON) {
		t.Fatalf("saved scenario result differs from inline:\nsaved:  %s\ninline: %s", savedJSON, inlineJSON)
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
