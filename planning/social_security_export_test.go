package planning

import (
	"encoding/json"
	"os"
	"testing"
)

func TestSocialSecurityClaimingForecastReplay(t *testing.T) {
	base, err := os.ReadFile("../examples/social-security-claiming/base-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, bBirth, pairs string
		reverse             bool
		// Each segment starts at the next entitlement month. The last
		// segment includes the first month after all payments have stopped.
		segments   [][2]int
		floorCents int64
	}{
		{"70-62", "1964-01-02", `, "claimPairs":[{"aAgeMonths":840,"bAgeMonths":744}]`, false,
			[][2]int{{96, 700}, {120, 4920}, {132, 3720}, {1, 0}}, 372000},
		{"grid winner 70-66", "1964-01-02", "", false,
			[][2]int{{48, 0}, {48, 933}, {120, 5153}, {132, 3719}, {1, 0}}, 371900},
		{"unequal ages", "1968-01-02", `, "claimPairs":[{"aAgeMonths":804,"bAgeMonths":744}]`, false,
			[][2]int{{48, 0}, {12, 700}, {156, 4050}, {132, 3000}, {1, 0}}, 300000},
		{"younger spouse first", "1968-01-02", `, "claimPairs":[{"aAgeMonths":744,"bAgeMonths":804}]`, true,
			[][2]int{{48, 0}, {12, 700}, {156, 4050}, {132, 3000}, {1, 0}}, 300000},
		{"step above age 75", "1954-02-02", `, "claimPairs":[{"aAgeMonths":840,"bAgeMonths":744}]`, false,
			nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := `{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"}`
			b := `{"birthDate":"` + tc.bBirth + `","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-01"}`
			if tc.reverse {
				a, b = b, a
			}
			var req SocialSecurityClaimingRequest
			if err := json.Unmarshal([]byte(`{"spouses":[`+a+`,`+b+`]`+tc.pairs+`}`), &req); err != nil {
				t.Fatal(err)
			}
			comparison, err := CompareSocialSecurityClaiming(t.Context(), req)
			if err != nil || comparison.Status != "complete" || comparison.ForecastInputs == nil {
				t.Fatalf("comparison status %q, error %v", comparison.Status, err)
			}
			f := comparison.ForecastInputs
			if tc.segments == nil {
				if f.Status != "unavailable" || f.Reason != "schedule_not_representable" || f.Earners != nil || f.SocialSecurity != nil || f.LifeEvents != nil {
					t.Fatal(f)
				}
				return
			}
			if f.Status != "available" || f.OriginMonth != "2026-01" || len(f.LifeEvents) != 2 || len(f.Earners) != 2 {
				t.Fatal(f)
			}
			survivor := 1
			if tc.reverse {
				survivor = 0
			}
			e := f.LifeEvents[0].Parameters.SSSurvivorElection
			if e == nil || int(e.EarnerIndex) != survivor || e.MonthlyEntitlement.Cents() != tc.floorCents {
				t.Fatal("survivor floor", e)
			}
			var p Plan
			if err := json.Unmarshal(base, &p); err != nil {
				t.Fatal(err)
			}
			p.Earners, p.SocialSecurity, p.LifeEvents = f.Earners, f.SocialSecurity, f.LifeEvents
			want := []int64{0}
			for _, segment := range tc.segments {
				for range segment[0] {
					want = append(want, int64(segment[1])*100)
				}
			}
			rows, err := Forecast(t.Context(), p, len(want)-1)
			if err != nil || len(rows) != len(want) {
				t.Fatalf("rows %d want %d, error %v", len(rows), len(want), err)
			}
			for m, cents := range want {
				if got := rows[m].RetirementSpending.Funded.Cents(); got != cents {
					t.Fatalf("row %d funded %d cents, want %d", m, got, cents)
				}
			}
		})
	}

	t.Run("fractional months and simultaneous deaths replay cent for cent", func(t *testing.T) {
		for _, tc := range []struct {
			name, body string
		}{
			{"july DRC step and midyear claim", `{"spouses":[{"birthDate":"1964-01-15","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-07"},{"birthDate":"1964-01-15","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2055-03"}],"claimPairs":[{"aAgeMonths":822,"bAgeMonths":749}]}`},
			{"same-month deaths", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2044-01"}],"claimPairs":[{"aAgeMonths":744,"bAgeMonths":744}]}`},
			{"sub-dollar excess", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1499.90"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":804,"bAgeMonths":804}]}`},
			{"one-earner 62/62", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"0.00"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":744,"bAgeMonths":744}]}`},
			{"one-earner 67/67", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"0.00"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":804,"bAgeMonths":804}]}`},
			{"one-earner 70/62", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"0.00"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":840,"bAgeMonths":744}]}`},
			{"one-earner 70/67", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"0.00"},"deathMonth":"2055-01"}],"claimPairs":[{"aAgeMonths":840,"bAgeMonths":804}]}`},
			{"single-worker 62", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"}],"claimPairs":[{"aAgeMonths":744}]}`},
			{"single-worker 67", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"}],"claimPairs":[{"aAgeMonths":804}]}`},
			{"single-worker 70", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-01"}],"claimPairs":[{"aAgeMonths":840}]}`},
			{"single-worker july DRC step", `{"spouses":[{"birthDate":"1964-01-15","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2044-07"}],"claimPairs":[{"aAgeMonths":822}]}`},
			{"pre-claim death at 68 before 70 claim", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2032-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2054-01"}],"claimPairs":[{"aAgeMonths":840,"bAgeMonths":744}]}`},
			{"pre-claim death at 68 with 81-pair grid winner", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2032-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2054-01"}]}`},
			{"early survivor at age 60 origin", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2024-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2054-01"}],"claimPairs":[{"aAgeMonths":804,"bAgeMonths":804}]}`},
			{"early survivor at age 60 higher-earner own step", `{"spouses":[{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2024-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2054-01"}],"claimPairs":[{"aAgeMonths":804,"bAgeMonths":804}]}`},
			{"early survivor at age 63 with RIB-LIM", `{"spouses":[{"birthDate":"1960-01-02","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2027-01"},{"birthDate":"1964-01-02","monthlyPia":{"currency":"USD","amount":"1000.00"},"deathMonth":"2054-01"}],"claimPairs":[{"aAgeMonths":744,"bAgeMonths":744}]}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var req SocialSecurityClaimingRequest
				if err := json.Unmarshal([]byte(tc.body), &req); err != nil {
					t.Fatal(err)
				}
				comparison, err := CompareSocialSecurityClaiming(t.Context(), req)
				if err != nil || comparison.Status != "complete" || comparison.ForecastInputs == nil || comparison.ForecastInputs.Status != "available" {
					t.Fatalf("comparison %+v err %v", comparison, err)
				}
				f := comparison.ForecastInputs
				if len(f.Earners) != len(req.Spouses) || len(f.LifeEvents) != len(req.Spouses) {
					t.Fatalf("expected %d earners and lifeEvents, got %d and %d", len(req.Spouses), len(f.Earners), len(f.LifeEvents))
				}
				if len(req.Spouses) == 1 && f.LifeEvents[0].Parameters.SSSurvivorElection != nil {
					t.Fatalf("single-worker export should not include ssSurvivorElection: %+v", f.LifeEvents[0].Parameters.SSSurvivorElection)
				}
				var p Plan
				if err := json.Unmarshal(base, &p); err != nil {
					t.Fatal(err)
				}
				p.Earners, p.SocialSecurity, p.LifeEvents = f.Earners, f.SocialSecurity, f.LifeEvents
				selected := comparison.Pairs[0]
				if comparison.BestPair != nil {
					for _, row := range comparison.Pairs {
						if row.AAgeMonths == comparison.BestPair.AAgeMonths && row.BAgeMonths == comparison.BestPair.BAgeMonths {
							selected = row
							break
						}
					}
				}
				want := []int64{0}
				for _, period := range selected.Periods {
					s, _ := parseClaimMonthForTest(period.StartMonth)
					e, _ := parseClaimMonthForTest(period.EndMonth)
					var total int64
					for _, recipient := range period.Recipients {
						total += recipient.Total.Cents()
					}
					for range e - s {
						want = append(want, total)
					}
				}
				want = append(want, 0)
				rows, err := Forecast(t.Context(), p, len(want)-1)
				if err != nil || len(rows) != len(want) {
					t.Fatalf("rows %d want %d, error %v", len(rows), len(want), err)
				}
				for m, cents := range want {
					if got := rows[m].RetirementSpending.Funded.Cents(); got != cents {
						t.Fatalf("row %d funded %d cents, want %d", m, got, cents)
					}
				}
			})
		}
	})
}

func parseClaimMonthForTest(ym string) (int, error) {
	var y, m int
	if _, err := json.Marshal(ym); err != nil {
		return 0, err
	}
	y = int(ym[0]-'0')*1000 + int(ym[1]-'0')*100 + int(ym[2]-'0')*10 + int(ym[3]-'0')
	m = int(ym[5]-'0')*10 + int(ym[6]-'0')
	return y*12 + m - 1, nil
}
