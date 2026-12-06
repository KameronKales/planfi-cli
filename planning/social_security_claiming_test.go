package planning_test

import (
	"context"
	p "github.com/KameronKales/planfi-cli/planning"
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
