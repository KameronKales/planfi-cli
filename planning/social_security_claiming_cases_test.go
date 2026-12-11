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
		req := p.SocialSecurityClaimingRequest{Spouses: []p.SocialSecurityClaimingSpouse{
			claimingSpouse("1960-01-02", 300000, "2026-09"),
			claimingSpouse("1960-01-02", 100000, "2040-01"),
		}}
		if row := onePair(req, 744, 744); row.Status != "complete" || periodAt(t, row, "2026-09")[1].Total.Cents() != 247500 {
			t.Fatalf("at survivor FRA: %+v", row)
		}
		req.Spouses[0].DeathMonth = "2026-08"
		if row := onePair(req, 744, 744); row.Status != "unsupported" || len(row.Reasons) != 1 || row.Reasons[0].Code != "survivor_below_fra" {
			t.Fatalf("one month before survivor FRA: %+v", row)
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
	t.Run("survivor FRA boundary", func(t *testing.T) {
		req := claimingHousehold()
		req.Spouses[0].DeathMonth = "2031-01"
		if row := onePair(req, 744, 744); row.Status != "complete" || periodAt(t, row, "2031-01")[1].Total.Cents() != 247500 {
			t.Fatalf("%+v", row)
		}
		req.Spouses[0].DeathMonth = "2030-12"
		res := onePairResult(req, 744, 744)
		row := res.Pairs[0]
		if res.Status != "unsupported" || res.BestPair != nil || res.ForecastInputs != nil || row.LifetimeBenefits != nil || row.PresentValue != nil || row.Periods != nil ||
			len(row.Reasons) != 1 || row.Reasons[0].Code != "survivor_below_fra" || row.Reasons[0].Pointer != "/spouses/0/deathMonth" {
			t.Fatalf("%+v", res)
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
	})
	t.Run("mixed rows withhold the winner and export", func(t *testing.T) {
		req := claimingHousehold()
		req.Spouses[0].DeathMonth = "2033-06"
		req.ClaimPairs = []p.SocialSecurityClaimPair{{AAgeMonths: 744, BAgeMonths: 744}, {AAgeMonths: 840, BAgeMonths: 744}}
		res := compareClaiming(t, req)
		if res.Status != "unsupported" || res.BestPair != nil || res.ForecastInputs != nil ||
			res.Pairs[0].Status != "complete" || res.Pairs[0].LifetimeBenefits == nil ||
			res.Pairs[1].Status != "unsupported" || res.Pairs[1].Reasons[0].Code != "death_before_both_claims" || res.Pairs[1].LifetimeBenefits != nil {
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
