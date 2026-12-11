package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	p "github.com/KameronKales/planfi-cli/planning"
)

func claimingSpouse(birth string, piaCents int64, death string) p.SocialSecurityClaimingSpouse {
	return p.SocialSecurityClaimingSpouse{BirthDate: birth, MonthlyPIA: claimingPIA(piaCents), DeathMonth: death}
}

func onePair(req p.SocialSecurityClaimingRequest, a, b int) p.SocialSecurityClaimingRow {
	return onePairResult(req, a, b).Pairs[0]
}

func onePairResult(req p.SocialSecurityClaimingRequest, a, b int) p.SocialSecurityClaimingResult {
	req.ClaimPairs = []p.SocialSecurityClaimPair{{AAgeMonths: a, BAgeMonths: b}}
	res, err := p.CompareSocialSecurityClaiming(context.Background(), req)
	if err != nil {
		panic(err)
	}
	return res
}

// periodAt returns the recipients paid in an entitlement month.
func periodAt(t *testing.T, row p.SocialSecurityClaimingRow, month string) []p.SocialSecurityClaimingPayment {
	t.Helper()
	for _, period := range row.Periods {
		if period.StartMonth <= month && month < period.EndMonth {
			return period.Recipients
		}
	}
	t.Fatalf("no period covers %s in %+v", month, row.Periods)
	return nil
}

func dollars(u p.USD) int64 { return u.Cents() / 100 }

// AC2: calendar and statutory neighbors, each derived by hand in the comments.
func TestSocialSecurityClaimingCalendarNeighbors(t *testing.T) {
	t.Run("January 15 births start in February with 59 reduction months", func(t *testing.T) {
		req := claimingHousehold()
		req.Spouses[0].BirthDate, req.Spouses[1].BirthDate = "1964-01-15", "1964-01-15"
		res := onePairResult(req, 744, 744)
		row := res.Pairs[0]
		// 1000 × (1 − 36/180 − 23/240) = 704.16 → 704.1 → $704.
		// 500 × (1 − 36/144 − 23/240) = 327.08 → 327.0 → $327.
		// 3000 × 169/240 = 2112.50 → $2112.
		b := row.Periods[0].Recipients[1]
		if res.ValuationMonth != "2026-02" || row.AClaimMonth != "2026-02" || row.BClaimMonth != "2026-02" ||
			dollars(b.Own) != 704 || dollars(b.SpousalExcess) != 327 || dollars(row.Periods[0].Recipients[0].Own) != 2112 {
			t.Fatalf("%+v", row)
		}
	})
	t.Run("four-year age gap and reversed input order", func(t *testing.T) {
		req := claimingHousehold()
		req.Spouses[1].BirthDate = "1968-01-02"
		row := onePair(req, 804, 744)
		if row.AClaimMonth != "2031-01" || row.BClaimMonth != "2030-01" {
			t.Fatalf("claim months %s %s", row.AClaimMonth, row.BClaimMonth)
		}
		if b := periodAt(t, row, "2030-06")[1]; b.Total.Cents() != 70000 || b.SpousalExcess.Cents() != 0 {
			t.Fatalf("B before A files %+v", b)
		}
		// A files when B is 63: 500 × (1 − 36/144 − 12/240) = 350.
		if b := periodAt(t, row, "2031-01")[1]; b.Own.Cents() != 70000 || b.SpousalExcess.Cents() != 35000 || b.Total.Cents() != 105000 {
			t.Fatalf("B after A files %+v", b)
		}
		rev := req
		rev.Spouses = []p.SocialSecurityClaimingSpouse{req.Spouses[1], req.Spouses[0]}
		swapped := onePair(rev, 744, 804)
		if *swapped.LifetimeBenefits != *row.LifetimeBenefits || len(swapped.Periods) != len(row.Periods) {
			t.Fatalf("reversed %+v vs %+v", swapped, row)
		}
		for i, period := range row.Periods {
			other := swapped.Periods[i]
			if period.StartMonth != other.StartMonth || period.EndMonth != other.EndMonth ||
				period.Recipients[0] != other.Recipients[1] || period.Recipients[1] != other.Recipients[0] {
				t.Fatalf("period %d %+v vs %+v", i, period, other)
			}
		}
	})
	t.Run("equal PIAs report a known zero excess", func(t *testing.T) {
		req := claimingHousehold()
		req.Spouses[1].MonthlyPIA = claimingPIA(300000)
		row := onePair(req, 804, 804)
		raw, err := json.Marshal(periodAt(t, row, "2032-01")[1])
		if err != nil || !strings.Contains(string(raw), `"spousalExcess":{"currency":"USD","amount":"0.00"}`) {
			t.Fatalf("%s %v", raw, err)
		}
	})
	t.Run("reduced worker award above the 82.5 percent floor", func(t *testing.T) {
		// A at 66: 3000 × (1 − 12/180) = 2800 > 2475 = 82.5% × 3000.
		row := onePair(claimingHousehold(), 792, 804)
		if b := periodAt(t, row, "2050-01")[1]; b.Total.Cents() != 280000 || b.SurvivorExcess.Cents() != 180000 {
			t.Fatalf("%+v", b)
		}
	})
	t.Run("lower earner dies first", func(t *testing.T) {
		req := claimingHousehold()
		req.Spouses[0].DeathMonth, req.Spouses[1].DeathMonth = "2050-01", "2040-01"
		row := onePair(req, 840, 744)
		// B's survivor rate is max(700, 825) and cannot exceed A's 3720.
		if a := periodAt(t, row, "2045-01"); a[0].Total.Cents() != 372000 || a[0].SurvivorExcess.Cents() != 0 || a[1].Total.Cents() != 0 {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("January 1 births belong to the prior FRA cohort", func(t *testing.T) {
		for _, tc := range []struct {
			birth string
			own   int64
		}{
			// 1959 cohort FRA 66y10m from attainment in December 1959: 57 months, 1000 × 171/240.
			{"1960-01-01", 712},
			// 1960 cohort FRA 67: 60 months, 1000 × 168/240.
			{"1960-01-02", 700},
		} {
			req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
				claimingSpouse("1960-01-02", 300000, "2045-01"), claimingSpouse(tc.birth, 100000, "2050-01"),
			}}
			row := onePair(req, 840, 744)
			if row.BClaimMonth != "2022-01" || dollars(periodAt(t, row, "2022-01")[1].Own) != tc.own {
				t.Fatalf("%s: %+v", tc.birth, row)
			}
		}
	})
	t.Run("1955 retirement FRA of 66 and 2 months", func(t *testing.T) {
		// Born March 10, 1955: first month 62 throughout is April 2017; FRA May 2021; 49 months early.
		req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1955-03-10", 100000, "2040-01"), claimingSpouse("1955-03-10", 100000, "2045-01"),
		}}
		row := onePair(req, 744, 744)
		if row.AClaimMonth != "2017-04" || dollars(row.Periods[0].Recipients[0].Own) != 745 {
			t.Fatalf("%+v", row)
		}
	})
	t.Run("36-month reduction boundary", func(t *testing.T) {
		for _, tc := range []struct {
			age  int
			own  int64
			when string
		}{{769, 805, "2028-02"}, {768, 800, "2028-01"}, {767, 795, "2027-12"}} {
			row := onePair(claimingHousehold(), 840, tc.age)
			if row.BClaimMonth != tc.when || dollars(periodAt(t, row, tc.when)[1].Own) != tc.own {
				t.Fatalf("age %d: %+v", tc.age, row.Periods[0])
			}
		}
	})
	t.Run("delayed credits apply the following January before 70", func(t *testing.T) {
		row := onePair(claimingHousehold(), 822, 744)
		if row.AClaimMonth != "2032-07" || dollars(periodAt(t, row, "2032-07")[0].Own) != 3240 || dollars(periodAt(t, row, "2033-01")[0].Own) != 3360 {
			t.Fatalf("%+v", row.Periods)
		}
		if row := onePair(claimingHousehold(), 840, 744); dollars(periodAt(t, row, "2034-01")[0].Own) != 3720 {
			t.Fatalf("age 70 %+v", row.Periods)
		}
	})
	t.Run("sub-dollar excess is payable", func(t *testing.T) {
		req := claimingHousehold()
		req.Spouses[1].MonthlyPIA = claimingPIA(149990)
		b := periodAt(t, onePair(req, 804, 804), "2032-01")[1]
		if b.Own.Cents() != 149900 || b.SpousalExcess.Cents() != 10 || b.Total.Cents() != 149910 {
			t.Fatalf("%+v", b)
		}
	})
	t.Run("transitional survivor FRA differs from retirement FRA", func(t *testing.T) {
		// 1960 cohort: retirement FRA is 67y0m (2027-01), survivor FRA is 66y8m (2026-09).
		// Use pre-claim death (pair 67/62) so RIB-LIM does not mask the 1-month reduction.
		req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1960-01-02", 300000, "2026-09"),
			claimingSpouse("1960-01-02", 100000, "2040-01"),
		}}
		// At survivor FRA (66y8m, rf=0): 100% × $3,000 = $3,000 ($700 own + $2,300 survivor).
		if row := onePair(req, 804, 744); row.Status != "complete" || periodAt(t, row, "2026-09")[1].Total.Cents() != 300000 {
			t.Fatalf("at survivor FRA: %+v", row)
		}
		// One month before survivor FRA (66y7m, rf=1, totalMonths=80):
		// 3000 × (1 − 57/(200×80)) = 2989.3125 → 2989.30; survivor excess 2289.30 → $2,289; total $2,989.
		req.Spouses[0].DeathMonth = "2026-08"
		if row := onePair(req, 804, 744); row.Status != "complete" || periodAt(t, row, "2026-08")[1].Total.Cents() != 298900 {
			t.Fatalf("one month before survivor FRA: %+v", row)
		}
		// With early worker claim at 62, RIB-LIM ($2,475) still caps both months.
		if row := onePair(req, 744, 744); row.Status != "complete" || periodAt(t, row, "2026-08")[1].Total.Cents() != 247500 {
			t.Fatalf("one month before survivor FRA with RIB-LIM: %+v", row)
		}
	})
}

// AC3: ranking, incompleteness and errors.
func TestSocialSecurityClaimingRankingAndIncomplete(t *testing.T) {
	t.Run("monthly pair between birthdays", func(t *testing.T) {
		// 62y5m is June 2026: 55 months early, 1000 × (1 − 36/180 − 19/240) = 720.83 → $720.
		row := onePair(claimingHousehold(), 840, 749)
		if row.BClaimMonth != "2026-06" || dollars(row.Periods[0].Recipients[1].Own) != 0 || dollars(periodAt(t, row, "2026-06")[1].Own) != 720 {
			t.Fatalf("%+v", row.Periods[:2])
		}
	})
	t.Run("list permutation and tie", func(t *testing.T) {
		req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1964-01-02", 200000, "2050-01"), claimingSpouse("1964-01-02", 200000, "2050-01"),
		}}
		req.ClaimPairs = []p.SocialSecurityClaimPair{{AAgeMonths: 804, BAgeMonths: 744}, {AAgeMonths: 744, BAgeMonths: 804}}
		res := compareClaiming(t, req)
		req.ClaimPairs[0], req.ClaimPairs[1] = req.ClaimPairs[1], req.ClaimPairs[0]
		again := compareClaiming(t, req)
		first, second := res.Pairs[0], res.Pairs[1]
		if first.AAgeMonths != 744 || *first.PresentValue != *second.PresentValue || *res.BestPair != (p.SocialSecurityClaimPair{AAgeMonths: 744, BAgeMonths: 804}) {
			t.Fatalf("tie %+v %+v best %+v", first, second, res.BestPair)
		}
		a, _ := json.Marshal(res)
		b, _ := json.Marshal(again)
		if string(a) != string(b) {
			t.Fatal("result depends on request order")
		}
	})
	t.Run("positive real discount rate", func(t *testing.T) {
		req := claimingHousehold()
		req.AnnualRealDiscountRate = 0.03
		row := onePair(req, 840, 744)
		var pv float64
		for m := range 348 {
			cash := 3720.0
			switch {
			case m < 96:
				cash = 700
			case m < 216:
				cash = 4920
			}
			pv += cash / math.Pow(1.03, float64(m)/12)
		}
		if want := int64(math.Round(pv * 100)); row.PresentValue.Cents() != want || row.LifetimeBenefits.Cents() != 114864000 {
			t.Fatalf("PV %d cents, want %d", row.PresentValue.Cents(), want)
		}
	})
	t.Run("survivor FRA and age-60 boundaries", func(t *testing.T) {
		// 1964 cohort: survivor FRA 67y0m (2031-01), minimum survivor age 60y0m (2024-01).
		req := claimingHousehold()
		req.Spouses[0].DeathMonth = "2031-01"
		if row := onePair(req, 744, 744); row.Status != "complete" || periodAt(t, row, "2031-01")[1].Total.Cents() != 247500 {
			t.Fatalf("at survivor FRA: %+v", row)
		}
		// One month before survivor FRA (2030-12): RIB-LIM caps 62/62 at $2,475 (lifetime 59×3125 + 289×2475 = $899,650).
		req.Spouses[0].DeathMonth = "2030-12"
		if row := onePair(req, 744, 744); row.Status != "complete" || periodAt(t, row, "2030-12")[1].Total.Cents() != 247500 || row.LifetimeBenefits.Cents() != 89965000 {
			t.Fatalf("one month before survivor FRA with RIB-LIM: %+v", row)
		}
		// One month before survivor FRA with pre-claim death (70/62): rf=1/84 → 3000 × (1 − 57/16800) = 2989.80; excess 2289.80 → $2,289; total $2,989.
		if row := onePair(req, 840, 744); row.Status != "complete" || periodAt(t, row, "2030-12")[1].Total.Cents() != 298900 {
			t.Fatalf("one month before survivor FRA pre-claim: %+v", row)
		}
		// Age 59y11m (2023-12) is below minimum survivor age 60 -> unsupported.
		req.Spouses[0].DeathMonth = "2023-12"
		res := onePairResult(req, 744, 744)
		row := res.Pairs[0]
		if res.Status != "unsupported" || res.BestPair != nil || res.ForecastInputs != nil || row.LifetimeBenefits != nil || row.PresentValue != nil || row.Periods != nil ||
			len(row.Reasons) != 1 || row.Reasons[0].Code != "survivor_below_min_age" || row.Reasons[0].Pointer != "/spouses/0/deathMonth" {
			t.Fatalf("age 59y11m: %+v", res)
		}
		// Exact age 60y0m (2024-01) is supported at 71.5% × $3,000 = $2,145, shifting valuationMonth to 2024-01.
		req.Spouses[0].DeathMonth = "2024-01"
		res = onePairResult(req, 804, 804)
		row = res.Pairs[0]
		if res.Status != "complete" || res.ValuationMonth != "2024-01" || res.BestPair == nil || res.ForecastInputs == nil ||
			periodAt(t, row, "2024-01")[1].Total.Cents() != 214500 || periodAt(t, row, "2031-01")[1].Own.Cents() != 100000 ||
			periodAt(t, row, "2031-01")[1].SurvivorExcess.Cents() != 114500 || row.LifetimeBenefits.Cents() != 372*214500 {
			t.Fatalf("age 60y0m: %+v", res)
		}
	})
	t.Run("same-month deaths have no survivor months", func(t *testing.T) {
		req := claimingHousehold()
		req.Spouses[1].DeathMonth = "2044-01"
		row := onePair(req, 744, 744)
		// 216 months × (2100 + 700 + 325).
		if row.LifetimeBenefits.Cents() != 216*312500 || row.Periods[len(row.Periods)-1].EndMonth != "2044-01" {
			t.Fatalf("%+v", row)
		}
		// Simultaneous deaths before age 62 eligibility return unsupported without panicking.
		req.Spouses[0].DeathMonth, req.Spouses[1].DeathMonth = "2025-01", "2025-01"
		res := onePairResult(req, 744, 744)
		if res.Status != "unsupported" || res.BestPair != nil || len(res.Pairs[0].Reasons) != 1 || res.Pairs[0].Reasons[0].Code != "death_before_eligibility" {
			t.Fatalf("both die before eligibility: %+v", res)
		}
	})
	t.Run("pre-claim worker death mid-delay completes with winner and export", func(t *testing.T) {
		req := claimingHousehold()
		req.Spouses[0].DeathMonth = "2033-06"
		req.ClaimPairs = []p.SocialSecurityClaimPair{{AAgeMonths: 744, BAgeMonths: 744}, {AAgeMonths: 840, BAgeMonths: 744}}
		res := compareClaiming(t, req)
		// 70/62: A dies June 2033 with 29 accrued DRC months (2031-01..2033-05) → 3000 × (1 + 29/150) = $3,580.
		// Lifetime: 89 × $700 + 259 × $3,580 = $62,300 + $927,220 = $989,520.
		if res.Status != "complete" || res.BestPair == nil || *res.BestPair != (p.SocialSecurityClaimPair{AAgeMonths: 840, BAgeMonths: 744}) ||
			res.ForecastInputs == nil || res.ForecastInputs.Status != "available" ||
			res.Pairs[0].LifetimeBenefits.Cents() != 91915000 || res.Pairs[1].LifetimeBenefits.Cents() != 98952000 ||
			periodAt(t, res.Pairs[1], "2033-06")[1].Total.Cents() != 358000 {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("declared and detected unsupported elections", func(t *testing.T) {
		for _, tc := range []struct {
			name, code, pointer string
			edit                func(*p.SocialSecurityClaimingRequest)
		}{
			{"both zero PIAs", "no_own_record", "/spouses/0/monthlyPia", func(r *p.SocialSecurityClaimingRequest) {
				r.Spouses[0].MonthlyPIA = claimingPIA(0)
				r.Spouses[1].MonthlyPIA = claimingPIA(0)
			}},
			{"pre-deemed cohort", "pre_deemed_filing_cohort", "/spouses/0/birthDate", func(r *p.SocialSecurityClaimingRequest) { r.Spouses[0].BirthDate = "1954-01-01" }},
			{"restricted application", "restricted_application", "/specialCircumstances/0", func(r *p.SocialSecurityClaimingRequest) { r.SpecialCircumstances = []string{"restricted_application"} }},
			{"divorced or remarried", "divorced_or_remarried", "/specialCircumstances/0", func(r *p.SocialSecurityClaimingRequest) { r.SpecialCircumstances = []string{"divorced_or_remarried"} }},
			{"disability", "disability", "/specialCircumstances/0", func(r *p.SocialSecurityClaimingRequest) { r.SpecialCircumstances = []string{"disability"} }},
			{"child in care", "child_in_care_or_family_maximum", "/specialCircumstances/0", func(r *p.SocialSecurityClaimingRequest) {
				r.SpecialCircumstances = []string{"child_in_care_or_family_maximum"}
			}},
			{"earnings test", "earnings_test", "/specialCircumstances/0", func(r *p.SocialSecurityClaimingRequest) { r.SpecialCircumstances = []string{"earnings_test"} }},
			{"historical WEP/GPO", "historical_wep_gpo", "/specialCircumstances/0", func(r *p.SocialSecurityClaimingRequest) { r.SpecialCircumstances = []string{"historical_wep_gpo"} }},
			{"survivor switching", "survivor_switching", "/specialCircumstances/0", func(r *p.SocialSecurityClaimingRequest) { r.SpecialCircumstances = []string{"survivor_switching"} }},
		} {
			req := claimingHousehold()
			tc.edit(&req)
			res := onePairResult(req, 840, 744)
			if res.Status != "unsupported" || res.BestPair != nil || res.Pairs[0].Reasons[0].Code != tc.code || res.Pairs[0].Reasons[0].Pointer != tc.pointer {
				t.Fatalf("%s: %+v", tc.name, res)
			}
		}
	})
	t.Run("invalid input and cancellation", func(t *testing.T) {
		for _, tc := range []struct{ name, body, pointer string }{
			{"missing PIA", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","deathMonth":"2055-01"}]}`, "/spouses/1/monthlyPia"},
			{"null PIA", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":null,"deathMonth":"2055-01"}]}`, "/spouses/1/monthlyPia"},
			{"non-dime PIA", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.05"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}]}`, "/spouses/0/monthlyPia"},
			{"wrong currency", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"EUR","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}]}`, "/spouses/0/monthlyPia/currency"},
			{"negative PIA", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"-1.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}]}`, "/spouses/0/monthlyPia"},
			{"fractional age", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":744.5,"bAgeMonths":744}]}`, "/claimPairs/0/aAgeMonths"},
			{"age 841", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":744,"bAgeMonths":841}]}`, "/claimPairs/0/bAgeMonths"},
			{"empty list", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}],"claimPairs":[]}`, "/claimPairs"},
			{"duplicate pair", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":744,"bAgeMonths":744},{"aAgeMonths":744,"bAgeMonths":744}]}`, "/claimPairs/1"},
			{"death before birth", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"1963-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}]}`, "/spouses/0/deathMonth"},
			{"death after 120", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2084-02"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}]}`, "/spouses/0/deathMonth"},
			{"discount above 1", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}],"annualRealDiscountRate":1.01}`, "/annualRealDiscountRate"},
			{"single worker with bAgeMonths", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"}],"claimPairs":[{"aAgeMonths":804,"bAgeMonths":744}]}`, "/claimPairs/0/bAgeMonths"},
			{"two spouses missing bAgeMonths", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":804}]}`, "/claimPairs/0/bAgeMonths"},
			{"explicit zero bAgeMonths", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"}],"claimPairs":[{"aAgeMonths":804,"bAgeMonths":0}]}`, "/claimPairs/0/bAgeMonths"},
			{"three spouses", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"500.00"},"deathMonth":"2055-01"}]}`, "/spouses"},
		} {
			var req p.SocialSecurityClaimingRequest
			err := json.Unmarshal([]byte(tc.body), &req)
			if err == nil {
				_, err = p.CompareSocialSecurityClaiming(context.Background(), req)
			}
			pointer, _ := contractjson.Pointer(err)
			if err == nil || pointer != tc.pointer {
				t.Errorf("%s: pointer %q, error %v", tc.name, pointer, err)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res, err := p.CompareSocialSecurityClaiming(ctx, claimingHousehold())
		if !errors.Is(err, context.Canceled) || res.Pairs != nil {
			t.Fatalf("%+v %v", res, err)
		}
	})
}

// POMS RS 00615.301 / RS 00615.320 / RS 00615.704: pre-claim worker death
// (accrued DRCs) and early survivor claiming (age 60y0m to < survivor FRA).
func TestSocialSecurityClaimingPreClaimAndEarlySurvivor(t *testing.T) {
	t.Run("death at 68 before 70 claim and 81-pair default grid", func(t *testing.T) {
		req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1964-01-02", 300000, "2032-01"), // dies at exact age 68
			claimingSpouse("1964-01-02", 100000, "2054-01"), // dies at exact age 90
		}}
		res := compareClaiming(t, req)
		if res.Status != "complete" || len(res.Pairs) != 81 || res.BestPair == nil || res.ForecastInputs == nil || res.ForecastInputs.Status != "available" {
			t.Fatalf("expected complete 81-pair grid with winner and export, got status=%s pairs=%d best=%v export=%+v", res.Status, len(res.Pairs), res.BestPair, res.ForecastInputs)
		}
		for _, row := range res.Pairs {
			if row.Status != "complete" || row.LifetimeBenefits == nil || row.PresentValue == nil {
				t.Fatalf("unexpected incomplete row in 81-pair grid: %+v", row)
			}
		}
		// 68/62, 69/62, and 70/62 tie at 72×$700 + 264×$3,240 = $905,760; ascending A-age tie-break picks 68/62 (816/744).
		wantBest := p.SocialSecurityClaimPair{AAgeMonths: 816, BAgeMonths: 744}
		if *res.BestPair != wantBest {
			t.Fatalf("bestPair = %+v, want %+v", *res.BestPair, wantBest)
		}
		// Inspect 70/62 (index 8*9 + 0 = 72): 12 accrued DRCs (2031-01..2031-12) → $3,000 + $240 = $3,240 survivor base.
		row7062 := res.Pairs[8*9+0]
		if row7062.LifetimeBenefits.Cents() != 90576000 ||
			periodAt(t, row7062, "2026-01")[1].Total.Cents() != 70000 ||
			periodAt(t, row7062, "2032-01")[1].Own.Cents() != 70000 ||
			periodAt(t, row7062, "2032-01")[1].SurvivorExcess.Cents() != 254000 ||
			periodAt(t, row7062, "2032-01")[1].Total.Cents() != 324000 {
			t.Fatalf("70/62 pre-claim death at 68: %+v", row7062)
		}
		// Inspect 70/70 (index 80): B has not claimed own yet at 2032-01, collects $3,240 survivor immediately,
		// then at 2034-01 collects $1,240 own + $2,000 survivor excess = $3,240; lifetime 264×$3,240 = $855,360.
		row7070 := res.Pairs[80]
		if row7070.LifetimeBenefits.Cents() != 85536000 ||
			periodAt(t, row7070, "2032-01")[1].Own.Cents() != 0 ||
			periodAt(t, row7070, "2032-01")[1].SurvivorExcess.Cents() != 324000 ||
			periodAt(t, row7070, "2034-01")[1].Own.Cents() != 124000 ||
			periodAt(t, row7070, "2034-01")[1].SurvivorExcess.Cents() != 200000 {
			t.Fatalf("70/70 pre-claim death at 68: %+v", row7070)
		}
	})

	t.Run("pre-claim death before retirement FRA uses 100 percent PIA without RIB-LIM", func(t *testing.T) {
		// A born 1960-01-02 (retirement FRA 2027-01), dies 2026-01 (age 66 < FRA) before claiming at 67.
		// B born 1958-01-02 (survivor FRA 66y4m = 2024-05), age 68 at A's death, claims at 67 (2025-01, 4 DRC months).
		req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1960-01-02", 300000, "2026-01"),
			claimingSpouse("1958-01-02", 100000, "2048-01"),
		}}
		row := onePair(req, 804, 744)
		// B claimed at 62 (2020-01): 1958 cohort FRA 66y8m → 56 months early → 1000×(1−36/180−20/240) = $716.60 → $716.
		// Survivor base is 100% × $3,000 = $3,000 (not 82.5% RIB-LIM). Excess = $3,000 − $716.60 = $2,283.40 → $2,283; total $2,999.
		surv := periodAt(t, row, "2026-01")[1]
		if surv.Own.Cents() != 71600 || surv.SurvivorExcess.Cents() != 228300 || surv.Total.Cents() != 299900 {
			t.Fatalf("pre-claim < FRA survivor: %+v", surv)
		}
	})

	t.Run("survivor age 60 equals 71.5 percent with and without prior claim", func(t *testing.T) {
		// A born 1960-01-02 dies 2024-01 (age 64); B born 1964-01-02 is exact age 60y0m (rf=84/84 → 71.5%).
		req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1960-01-02", 300000, "2024-01"),
			claimingSpouse("1964-01-02", 100000, "2054-01"),
		}}
		// Pre-claim (67/67): 71.5% × $3,000 = $2,145 from 2024-01 to 2054-01 (360 months = $772,200).
		rowPre := onePair(req, 804, 804)
		if periodAt(t, rowPre, "2024-01")[1].Own.Cents() != 0 ||
			periodAt(t, rowPre, "2024-01")[1].SurvivorExcess.Cents() != 214500 ||
			periodAt(t, rowPre, "2031-01")[1].Own.Cents() != 100000 ||
			periodAt(t, rowPre, "2031-01")[1].SurvivorExcess.Cents() != 114500 ||
			rowPre.LifetimeBenefits.Cents() != 77220000 {
			t.Fatalf("age 60 pre-claim: %+v", rowPre)
		}
		// Early worker claim (62/62): A claimed 2022-01 ($2,100), RIB-LIM = $2,475 > $2,145 → 71.5% binds.
		// Lifetime: 24×$2,100 + 360×$2,145 = $50,400 + $772,200 = $822,600.
		rowEarly := onePair(req, 744, 744)
		if periodAt(t, rowEarly, "2024-01")[1].Total.Cents() != 214500 ||
			periodAt(t, rowEarly, "2026-01")[1].Own.Cents() != 70000 ||
			periodAt(t, rowEarly, "2026-01")[1].SurvivorExcess.Cents() != 144500 ||
			rowEarly.LifetimeBenefits.Cents() != 82260000 {
			t.Fatalf("age 60 early worker claim: %+v", rowEarly)
		}
	})

	t.Run("survivor age 63 with RIB-LIM vs without RIB-LIM and worker RIB above 82.5 percent", func(t *testing.T) {
		// A born 1960-01-02 dies 2027-01 (age 67); B born 1964-01-02 is exact age 63y0m (rf=48/84).
		// Unreduced age-63 factor: 1 − 57×48/(200×84) = 293/350 = 83.7142857% → $3,000 × 293/350 = $2,511.40.
		req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1960-01-02", 300000, "2027-01"),
			claimingSpouse("1964-01-02", 100000, "2054-01"),
		}}
		// Pair 62/62: A claimed 62 ($2,100), RIB-LIM = $2,475 < $2,511.40 → capped at $2,475.
		// Lifetime: 48×$2,100 + 12×$3,125 + 324×$2,475 = $100,800 + $37,500 + $801,900 = $940,200.
		rowRIBLim := onePair(req, 744, 744)
		if periodAt(t, rowRIBLim, "2027-01")[1].Own.Cents() != 70000 ||
			periodAt(t, rowRIBLim, "2027-01")[1].SurvivorExcess.Cents() != 177500 ||
			periodAt(t, rowRIBLim, "2027-01")[1].Total.Cents() != 247500 ||
			rowRIBLim.LifetimeBenefits.Cents() != 94020000 {
			t.Fatalf("age 63 RIB-LIM: %+v", rowRIBLim)
		}
		// Pair 67/62 (adjacent control without RIB-LIM): A dies in FRA month before claim → base $3,000, no RIB-LIM.
		// Age-63 rate = $2,511.40; B own = $700; excess = $1,811.40 → $1,811; total = $2,511.
		// Lifetime: 12×$700 + 324×$2,511 = $8,400 + $813,564 = $821,964.
		rowNoRIBLim := onePair(req, 804, 744)
		if periodAt(t, rowNoRIBLim, "2027-01")[1].SurvivorExcess.Cents() != 181100 ||
			periodAt(t, rowNoRIBLim, "2027-01")[1].Total.Cents() != 251100 ||
			rowNoRIBLim.LifetimeBenefits.Cents() != 82196400 {
			t.Fatalf("age 63 no RIB-LIM: %+v", rowNoRIBLim)
		}
		// Pair 65/62: A claimed 65 ($2,600 > $2,475), so RIB-LIM = $2,600.
		// At B age 63: age-reduced $2,511.40 < $2,600 → age reduction binds ($2,511).
		rowAge63Claim65 := onePair(req, 780, 744)
		if periodAt(t, rowAge63Claim65, "2027-01")[1].Total.Cents() != 251100 {
			t.Fatalf("age 63 with worker 65 claim: %+v", rowAge63Claim65)
		}
		// Move A's death to 2029-01 (B age 65, rf=24/84 → 643/700 × $3,000 = $2,755.70 > $2,600) → RIB-LIM $2,600 binds.
		req.Spouses[0].DeathMonth = "2029-01"
		rowAge65Claim65 := onePair(req, 780, 744)
		if periodAt(t, rowAge65Claim65, "2029-01")[1].Total.Cents() != 260000 {
			t.Fatalf("age 65 with worker 65 claim RIB-LIM: %+v", rowAge65Claim65)
		}
	})

	t.Run("younger survivor below FRA receives reduced share of deceased accrued DRCs", func(t *testing.T) {
		// POMS RS 00615.704: A born 1960-01-02 dies 2029-01 (age 69, pre-claim for 70 → 24 DRCs → $3,480 base).
		// B born 1968-01-02 is exact age 61y0m at 2029-01 (rf=72/84 → factor 529/700).
		// $3,480 × 529/700 = $2,629.8857 → dime-down $2,629.80 → payable $2,629 before B claims own at 62.
		req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1960-01-02", 300000, "2029-01"),
			claimingSpouse("1968-01-02", 100000, "2058-01"),
		}}
		row := onePair(req, 840, 744)
		if periodAt(t, row, "2029-01")[1].Total.Cents() != 262900 ||
			periodAt(t, row, "2030-01")[1].Own.Cents() != 70000 ||
			periodAt(t, row, "2030-01")[1].SurvivorExcess.Cents() != 192900 ||
			periodAt(t, row, "2030-01")[1].Total.Cents() != 262900 {
			t.Fatalf("younger survivor with deceased DRCs: %+v", row)
		}
	})

	t.Run("age 59 unsupported and positive discount rate when death precedes age 62", func(t *testing.T) {
		req := p.SocialSecurityClaimingRequest{
			Spouses: []p.SocialSecurityClaimingSpouse{
				claimingSpouse("1960-01-02", 300000, "2023-12"),
				claimingSpouse("1964-01-02", 100000, "2054-01"),
			},
			AnnualRealDiscountRate: 0.03,
		}
		res := onePairResult(req, 804, 804)
		if res.Status != "unsupported" || res.BestPair != nil || res.ForecastInputs != nil ||
			len(res.Pairs[0].Reasons) != 1 || res.Pairs[0].Reasons[0].Code != "survivor_below_min_age" ||
			res.Pairs[0].Reasons[0].Pointer != "/spouses/0/deathMonth" {
			t.Fatalf("age 59 unsupported: %+v", res)
		}
		// Both born 1964-01-02, A dies at exact age 60 (2024-01), r=0.03 must discount from valuationMonth 2024-01.
		req.Spouses[0].BirthDate = "1964-01-02"
		req.Spouses[0].DeathMonth = "2024-01"
		res = onePairResult(req, 804, 804)
		var wantPV float64
		for m := range 360 {
			wantPV += 2145.0 / math.Pow(1.03, float64(m)/12)
		}
		if res.Status != "complete" || res.ValuationMonth != "2024-01" ||
			res.Pairs[0].PresentValue.Cents() != int64(math.Round(wantPV*100)) {
			t.Fatalf("age 60 PV: %+v want %d", res, int64(math.Round(wantPV*100)))
		}
	})
}

func TestSocialSecurityClaimingBreakEvenVsEarliest(t *testing.T) {
	wantMonth := func(t *testing.T, label string, got *string, want string) {
		t.Helper()
		if got == nil || *got != want {
			t.Fatalf("%s: breakEvenVsEarliestMonth = %v, want %q", label, got, want)
		}
	}

	t.Run("golden 70/62, 70/66, and 62/62 at r=0 and r=0.03", func(t *testing.T) {
		// Independently derived on golden household (both born 1964-01-02, PIAs $3,000 / $1,000,
		// deaths 2044-01 / 2055-01, valuationMonth 2026-01):
		//   r=0:
		//     62/62: identical to baseline from origin -> 2026-01
		//     70/62: deficit at 2043-12 is -$17,400; survivor gain +$1,245/mo -> 14th survivor month = 2045-02 (+$30; 2045-01 is -$1,215)
		//     70/66: deficit at 2043-12 is -$11,856; survivor gain +$1,244/mo -> 10th survivor month = 2044-10 (+$584; 2044-09 is -$660)
		//   r=0.03 (monthly discounting (1.03)^(-m/12)):
		//     62/62: 2026-01
		//     70/62: 2051-08 (m=307, diff +$90.96; 2051-07 is -$493.49)
		//     70/66: 2052-02 (m=313, diff +$303.45; 2052-01 is -$271.97)
		for _, tc := range []struct {
			rate float64
			a, b int
			want string
		}{
			{0, 744, 744, "2026-01"},
			{0, 840, 744, "2045-02"},
			{0, 840, 792, "2044-10"},
			{0.03, 744, 744, "2026-01"},
			{0.03, 840, 744, "2051-08"},
			{0.03, 840, 792, "2052-02"},
		} {
			req := claimingHousehold()
			req.AnnualRealDiscountRate = tc.rate
			row := onePair(req, tc.a, tc.b)
			wantMonth(t, strings.Join([]string{row.AClaimMonth, row.BClaimMonth}, "/"), row.BreakEvenVsEarliestMonth, tc.want)
		}
	})

	t.Run("short longevity returns null and crosses on exact next death month", func(t *testing.T) {
		// For 70/62 at r=0, breakeven entitlement month is 2045-02.
		// Death month is exclusive, so deathMonth 2045-02 ends payments at 2045-01 (-$1,215) -> null,
		// while deathMonth 2045-03 includes 2045-02 (+$30) -> "2045-02".
		req := claimingHousehold()
		req.Spouses[1].DeathMonth = "2045-02"
		shortRow := onePair(req, 840, 744)
		if shortRow.Status != "complete" || shortRow.BreakEvenVsEarliestMonth != nil {
			t.Fatalf("expected complete row with nil breakeven, got %+v", shortRow)
		}
		raw, err := json.Marshal(shortRow)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"breakEvenVsEarliestMonth":null`) {
			t.Fatalf("expected explicit JSON null for breakEvenVsEarliestMonth, got %s", raw)
		}

		req.Spouses[1].DeathMonth = "2045-03"
		justCrosses := onePair(req, 840, 744)
		wantMonth(t, "death 2045-03", justCrosses.BreakEvenVsEarliestMonth, "2045-02")
	})

	t.Run("exact zero tie triggers breakeven month", func(t *testing.T) {
		// Equal $1,000 PIAs (no spousal excess), both born 1964-01-02:
		// (67, 62) vs (62, 62) at r=0: A forgoes 60 * $700 = $42,000, then gains $300/mo from 2031-01.
		// 42000 / 300 = 140 months exactly -> month 60 + 139 = 199 = 2042-08 (exact $0.00 diff).
		req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1964-01-02", 100000, "2050-01"),
			claimingSpouse("1964-01-02", 100000, "2050-01"),
		}}
		row := onePair(req, 804, 744)
		wantMonth(t, "exact $0 tie", row.BreakEvenVsEarliestMonth, "2042-08")
	})

	t.Run("unequal-age younger-spouse delay does not trigger pre-delay parity", func(t *testing.T) {
		// A born 1964-01-02 (firstLegal 2026-01), B born 1968-01-02 (firstLegal 2030-01).
		// (62, 67) matches (62, 62) during 2026-01..2029-12, falls behind by $61,500 during 2030-01..2034-12,
		// recovers only $51,300 during 2035-01..2043-12, and matches survivor payments afterward -> never overtakes (null).
		req := claimingHousehold()
		req.Spouses[1].BirthDate = "1968-01-02"
		row := onePair(req, 744, 804)
		if row.Status != "complete" || row.BreakEvenVsEarliestMonth != nil {
			t.Fatalf("expected nil breakeven for never-recovering younger-spouse delay, got %+v", row)
		}

		// A born 1968-01-02 (dies 2048-01), B born 1964-01-02 (dies 2055-01).
		// (70, 62) matches (62, 62) during 2026-01..2029-12, falls behind in 2030-01, and overtakes in 2051-02.
		req2 := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1968-01-02", 300000, "2048-01"),
			claimingSpouse("1964-01-02", 100000, "2055-01"),
		}}
		row2 := onePair(req2, 840, 744)
		wantMonth(t, "unequal-age 70/62", row2.BreakEvenVsEarliestMonth, "2051-02")

		// Reversing spouse order preserves the exact breakeven month.
		swapped := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{req2.Spouses[1], req2.Spouses[0]}}
		row2Swapped := onePair(swapped, 744, 840)
		wantMonth(t, "unequal-age swapped 62/70", row2Swapped.BreakEvenVsEarliestMonth, "2051-02")
	})

	t.Run("unsupported row omits breakEvenVsEarliestMonth in JSON", func(t *testing.T) {
		req := claimingHousehold()
		req.SpecialCircumstances = []string{"earnings_test"}
		unsupRow := onePair(req, 840, 744)
		raw, err := json.Marshal(unsupRow)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "breakEvenVsEarliestMonth") {
			t.Fatalf("unsupported row must omit breakEvenVsEarliestMonth, got %s", raw)
		}
	})
}
