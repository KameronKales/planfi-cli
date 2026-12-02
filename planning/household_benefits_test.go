package planning

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	engine "github.com/KameronKales/planfi-cli"
)

func benefitEarner(name string, age, retire float64) Earner {
	return Earner{Name: new(name), Age: age, RetirementAge: new(retire), AnnualSalary: new(USD{}), AnnualSalaryGrowthRate: new(0.0), WorkStatus: new(EarnersWorkStatusKindFullTime)}
}

func TestHouseholdBeneficiaryTiming(t *testing.T) {
	for _, full := range []bool{false, true} {
		p := retirementFixture(0, 0, 2400000, full)
		p.Years = 9
		p.LifeExpectancy = new(100.0)
		p.Earners = []Earner{benefitEarner("Older", 70, 70), benefitEarner("Younger", 62, 62)}
		base := SocialSecurity{MonthlyAmount: USDFromCents(200000), StartAge: 70, ClaimAge: new(70.0)}
		for _, owner := range []string{"index", "name", "spouse", "history"} {
			b := base
			switch owner {
			case "index", "history":
				b.EarnerIndex = new(Integer(1))
			case "name":
				b.Name = new("Younger")
			case "spouse":
				b.IsSpouse = new(true)
			}
			if owner == "history" {
				b.MonthlyAmount = USD{} // A positive payment must come from the earnings history.
				b.BirthYear = new(Integer(1964))
				b.FRA = new(67.0)
				for i := 1989; i < 2024; i++ {
					b.EarningsHistory = append(b.EarningsHistory, EarningsRecord{Year: Integer(i), Earnings: USDFromCents(3000000)})
				}
			}
			p.SocialSecurity = []SocialSecurity{b}
			rows, err := Forecast(t.Context(), p, 97)
			if err != nil {
				t.Fatal(err)
			}
			for m := 1; m <= 96; m++ {
				if s := rows[m].RetirementSpending; s.Funded.cents != 0 || s.Unmet.cents != 200000 {
					t.Fatalf("%s full=%v month %d %+v", owner, full, m, s)
				}
			}
			funded := rows[97].RetirementSpending.Funded.cents
			if funded <= 0 || (owner != "history" && funded != 200000) {
				t.Fatalf("%s full=%v month 97 funded %d", owner, full, funded)
			}
		}
		for _, invalid := range []SocialSecurity{base, {StartAge: 65, ClaimAge: new(67.0), EarnerIndex: new(Integer(1))}, {StartAge: 65, EarnerIndex: new(Integer(2))}} {
			p.SocialSecurity = []SocialSecurity{invalid}
			if _, err := Forecast(t.Context(), p, 1); err == nil || !strings.Contains(err.Error(), "socialSecurity") {
				t.Fatalf("invalid owner/claim accepted or unclear error: %v", err)
			}
		}

		p.Earners = []Earner{benefitEarner("Older", 70, 70), benefitEarner("Younger", 70, 70)}
		p.DesiredAnnualSpend = new(USDFromCents(4800000))
		// The records are in the opposite order from earners.
		p.SocialSecurity = []SocialSecurity{{EarnerIndex: new(Integer(1)), StartAge: 70, MonthlyAmount: USDFromCents(120000)}, {EarnerIndex: new(Integer(0)), StartAge: 70, MonthlyAmount: USDFromCents(240000)}}
		for _, supplemental := range []int64{0, 600000} {
			p.LifeEvents = []LifeEvent{{Type: LifeEventsTypeKindEarnerDeath, EarnerIndex: 1, Year: 1, Parameters: &LifeEventParameters{SSSurvivorAnnualBenefit: new(USDFromCents(supplemental)), SurvivorSpendingFactor: new(1.0)}}}
			rows, err := Forecast(t.Context(), p, 24)
			if err != nil {
				t.Fatal(err)
			}
			for m := 1; m <= 24; m++ {
				want := int64(360000)
				if m > 12 {
					want = 240000 + supplemental/12
				}
				if got := rows[m].RetirementSpending.Funded.cents; got != want {
					t.Fatalf("survivor full=%v month %d got %d want %d", full, m, got, want)
				}
			}
		}
		p.LifeEvents = []LifeEvent{{Type: LifeEventsTypeKindEarnerDeath, EarnerIndex: 1, Year: .5, Parameters: &LifeEventParameters{SSSurvivorAnnualBenefit: new(USDFromCents(600000)), SurvivorSpendingFactor: new(.9)}}}
		rows, err := Forecast(t.Context(), p, 8)
		if err != nil {
			t.Fatal(err)
		}
		if before, after := rows[6].RetirementSpending, rows[7].RetirementSpending; before.Required.cents != 400000 || before.Funded.cents != 360000 || after.Required.cents != 360000 || after.Funded.cents != 290000 {
			t.Fatalf("fractional survivor full=%v before %+v after %+v", full, before, after)
		}

	}
}

func TestHealthBridgeMonths(t *testing.T) {
	for _, full := range []bool{false, true} {
		for _, tc := range []struct {
			age, retire, end float64
			death            bool
			first, last      int
		}{{64.5, 64, 65, false, 1, 6}, {63.5, 64, 65, false, 7, 18}, {63.5, 64, 65, true, 7, 12}} {
			p := retirementFixture(0, 0, 0, full)
			p.Years = 2
			p.Earners = []Earner{benefitEarner("Member", tc.age, tc.retire)}
			p.Earners[0].HealthCoverageBridge = &HealthCoverageBridge{MonthlyPremium: USDFromCents(65000), EndAgeExclusive: tc.end}
			if tc.death {
				p.LifeEvents = []LifeEvent{{Type: LifeEventsTypeKindEarnerDeath, EarnerIndex: 0, Year: 1}}
			}
			rows, err := Forecast(t.Context(), p, 24)
			if err != nil {
				t.Fatal(err)
			}
			for m := 1; m <= 24; m++ {
				want := int64(0)
				if m >= tc.first && m <= tc.last {
					want = 65000
				}
				if got := rows[m].RetirementSpending.Required.cents; got != want {
					t.Fatalf("%+v full=%v month %d cost %d want %d", tc, full, m, got, want)
				}
			}
		}
	}
}

func TestMidyearRetirementKeepsWorkingMemberContributions(t *testing.T) {
	for _, full := range []bool{false, true} {
		p := retirementFixture(0, 0, 0, full)
		p.Earners = []Earner{benefitEarner("Retires", 63.5, 64), benefitEarner("Works", 52, 65)}
		for i, yearly := range []int64{120000, 240000} {
			p.Earners[i].AnnualSalary = new(USDFromCents(6000000))
			p.Earners[i].TaxAdvantagedAccounts = &EarnersTaxAdvantagedAccounts{Has401K: new(true), Employee401KContribution: new(USDFromCents(yearly))}
		}
		rows, err := Forecast(t.Context(), p, 12)
		if err != nil {
			t.Fatal(err)
		}
		// Both contribute $300 per month for six months. The working member
		// then contributes $200 per month, bringing invested assets to $3,000.
		if rows[6].LiquidNetWorth.cents != 180000 || rows[7].LiquidNetWorth.cents != 200000 || rows[12].LiquidNetWorth.cents != 300000 {
			t.Fatalf("full=%v balances %s %s %s", full, rows[6].LiquidNetWorth, rows[7].LiquidNetWorth, rows[12].LiquidNetWorth)
		}
	}
}

func TestMidyearDeathStopsWorkingIncomeAndContributions(t *testing.T) {
	for _, full := range []bool{false, true} {
		p := retirementFixture(0, 0, 0, full)
		p.Earners = []Earner{benefitEarner("First", 60, 70), benefitEarner("Second", 52, 70)}
		for i, salary := range []int64{12000000, 6000000} {
			p.Earners[i].AnnualSalary = new(USDFromCents(salary))
			p.Earners[i].TaxAdvantagedAccounts = &EarnersTaxAdvantagedAccounts{Has401K: new(true), Employee401KContribution: new(USDFromCents(int64(i+1) * 120000))}
		}
		p.LifeEvents = []LifeEvent{{Type: LifeEventsTypeKindEarnerDeath, EarnerIndex: 0, Year: .5}}
		// Mortgage draws up to $10,000 per month. The survivor earns $5,000
		// per month, so the unpaid $30,000 stays on the books after year one.
		p.RealEstate = []RealEstate{{InitialValue: USDFromCents(12000000), Mortgage: Mortgage{Principal: USDFromCents(12000000), Years: 1}}}
		rows, err := Forecast(t.Context(), p, 13)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []struct {
			month            int
			invested, equity int64
		}{{6, 180000, 6000000}, {7, 200000, 6500000}, {12, 300000, 9000000}, {13, 320000, 9500000}} {
			r := rows[want.month]
			if r.LiquidNetWorth.Cents() != want.invested || r.NetWorth.Cents()-r.LiquidNetWorth.Cents() != want.equity {
				t.Fatalf("full=%v month=%d net %s liquid %s, want invested %d equity %d", full, want.month, r.NetWorth, r.LiquidNetWorth, want.invested, want.equity)
			}
		}
	}
}

func TestLongTermCareForecastAndSpecialist(t *testing.T) {
	for _, tc := range []struct {
		name                                                       string
		duration, policyYears, wait, annual, benefit, growth, want float64
		last                                                       int
	}{
		{"expires", 3, 1, 0, 36500, 36500, 0, 73000, 36},
		{"waiting days", 1, 1, 90, 36500, 36500, 0, 9000, 3},
		{"fractional self insured", 1.5, 0, 0, 36500, 0, 0, 54750, 18},
		{"half-year wait then half-year coverage", 2, 0.5, 182.5, 12000, 12000, 0, 18000, 24},
		{"growing fractional care", 1.25, 0, 0, 12000, 0, .1, 15300, 15},
		{"short episode in waiting period", .25, 1, 365, 12000, 13000, 0, 3000, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			strategy := LongTermCareStrategyKindSelfInsure
			c := LongTermCare{CurrentAge: 70, CareStartAge: new(Integer(70)), CareDurationYears: new(tc.duration), AnnualCareCostToday: new(USDFromCents(int64(tc.annual * 100))), CareInflationRealRate: new(tc.growth), Strategy: &strategy}
			specialist := map[string]any{"currentAge": 70, "careStartAge": 70, "careDurationYears": tc.duration, "annualCareCostToday": tc.annual, "careInflationRealRate": tc.growth, "discountRate": 0, "probabilityNeedCare": 1}
			if tc.benefit > 0 {
				strategy = LongTermCareStrategyKindTraditional
				c.Policy = &LongTermCarePolicy{AnnualBenefit: new(USDFromCents(int64(tc.benefit * 100))), BenefitPeriodYears: new(tc.policyYears), EliminationPeriodDays: new(tc.wait), InflationProtectionPct: new(0.0)}
				specialist["policy"] = map[string]any{"annualBenefit": tc.benefit, "benefitPeriodYears": tc.policyYears, "eliminationPeriodDays": tc.wait, "inflationProtectionPct": 0, "annualPremium": 0}
			}
			specialist["strategy"] = strategy
			raw, err := json.Marshal(specialist)
			if err != nil {
				t.Fatal(err)
			}
			out, err := (engine.History{}).Calculate("long-term-care", raw)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, option := range out.(map[string]any)["options"].([]any) {
				o := option.(map[string]any)
				if o["strategy"] == string(strategy) {
					found = true
					if math.Abs(o["uncoveredGap"].(float64)-tc.want) > .005 {
						t.Fatalf("specialist uncovered gap %v want %.2f", o["uncoveredGap"], tc.want)
					}
				}
			}
			if !found {
				t.Fatal("specialist missing strategy")
			}
			for _, full := range []bool{false, true} {
				p := retirementFixture(0, 0, 0, full)
				p.Years = 3
				p.LongTermCare = &c
				rows, err := Forecast(t.Context(), p, 36)
				if err != nil {
					t.Fatal(err)
				}
				sum := int64(0)
				last := 0
				for m, row := range rows {
					got := row.RetirementSpending.Required.cents
					sum += got
					if got > 0 {
						last = m
					}
					if tc.name == "half-year wait then half-year coverage" && m >= 7 && m <= 12 && got != 0 {
						t.Fatalf("covered month %d required %d", m, got)
					}
				}
				if sum != int64(tc.want*100) || last != tc.last {
					t.Fatalf("full=%v cents %d last %d want %.0f last %d", full, sum, last, tc.want*100, tc.last)
				}
			}
		})
	}
}

func TestWorkingCareFundingAcrossRetirement(t *testing.T) {
	const annual = int64(1200000)
	for _, full := range []bool{false, true} {
		p := retirementFixture(200000, 1000000, 0, full)
		p.Years = 2
		p.Earners = []Earner{benefitEarner("First", 60, 60.5), benefitEarner("Second", 60, 61)}
		for i := range p.Earners {
			p.Earners[i].AnnualSalary = new(USDFromCents(4800000))
		}
		p.LongTermCare = &LongTermCare{CurrentAge: 60, CareStartAge: new(Integer(60)), CareDurationYears: new(1.5), AnnualCareCostToday: new(USDFromCents(annual)), CareInflationRealRate: new(0.0), ProbabilityNeedCare: new(0.0)}
		rows, err := Forecast(t.Context(), p, 19)
		if err != nil {
			t.Fatal(err)
		}
		for m, row := range rows {
			wantWorking, wantRetired := int64(0), int64(0)
			switch {
			case m >= 1 && m <= 6:
				wantWorking = 100000
			case m >= 7 && m <= 12:
				wantWorking, wantRetired = 50000, 50000
			case m >= 13 && m <= 18:
				wantRetired = 100000
			}
			w, r := row.WorkingCareSpending, row.RetirementSpending
			wantWorkingDraw := wantWorking
			if m <= 2 {
				wantWorkingDraw = 0
			}
			if w.Required.Cents() != wantWorking || w.Funded.Cents() != wantWorking || w.CashDraw.Cents() != wantWorkingDraw || r.Required.Cents() != wantRetired || (m <= 12 && r.Funded.Cents() != wantRetired) || (m >= 13 && r.Unmet.Cents() != wantRetired) {
				t.Fatalf("full=%v month %d working %+v retired %+v", full, m, w, r)
			}
		}
		s, err := SummarizeForecast(rows)
		if err != nil {
			t.Fatal(err)
		}
		if s.WorkingCareSpending.Funded.Cents() != 900000 || s.WorkingCareSpending.CashDraw.Cents() != 700000 || s.RetirementSpending.Funded.Cents() != 300000 || s.FirstWorkingCareCashDrawMonth == nil || *s.FirstWorkingCareCashDrawMonth != 3 || s.FirstWorkingCareShortfallMonth != nil || *s.FirstShortfallMonth != 13 {
			t.Fatalf("full=%v summary %+v", full, s)
		}

		// Working salaries are already reflected in the supplied savings. A
		// household without savings cannot fund a $1,000 month from gross pay.
		p.Stocks.InitialValue = USD{}
		p.Cash.InitialValue = USD{}
		p.Earners[0].RetirementAge = new(65.0)
		p.Earners[1].RetirementAge = new(65.0)
		unpaid, err := Forecast(t.Context(), p, 19)
		if err != nil {
			t.Fatal(err)
		}
		u, err := SummarizeForecast(unpaid)
		if err != nil {
			t.Fatal(err)
		}
		if u.FirstWorkingCareShortfallMonth == nil || *u.FirstWorkingCareShortfallMonth != 1 || u.FirstShortfallMonth != nil || u.WorkingCareSpending.Unmet.Cents() != 1800000 {
			t.Fatalf("full=%v unfunded %+v", full, u)
		}
		c, err := CompareForecasts(rows, unpaid)
		if err != nil || c.Difference.UnmetWorkingCareSpending.Cents() != 1800000 {
			t.Fatal(c.Difference, err)
		}
		independent := p
		independent.LongTermCare = nil
		decision, err := ComparePlans(t.Context(), independent, p)
		if err != nil {
			t.Fatal(err)
		}
		d := decision.Alternative.FirstSpendingShortfall
		if decision.Baseline.FirstSpendingShortfall != nil || d == nil || d.Month != 1 || d.Amount.Cents() != 100000 {
			t.Fatalf("full=%v decision %+v", full, d)
		}
	}
}

func TestWorkingCareInsuranceAndFractionalShares(t *testing.T) {
	for _, full := range []bool{false, true} {
		p := retirementFixture(0, 200000, 0, full)
		p.Earners = []Earner{benefitEarner("First", 60, 60), benefitEarner("Second", 60, 65)}
		p.LongTermCare = &LongTermCare{CurrentAge: 60, CareStartAge: new(Integer(61)), CareDurationYears: new(1.0), AnnualCareCostToday: new(USDFromCents(1200000)), CareInflationRealRate: new(0.0), Strategy: new(LongTermCareStrategyKindTraditional), Policy: &LongTermCarePolicy{AnnualPremium: new(USDFromCents(120012)), PremiumPayYears: new(Integer(1)), AnnualBenefit: new(USDFromCents(1200000)), BenefitPeriodYears: new(.5), EliminationPeriodDays: new(0.0)}}
		rows, err := Forecast(t.Context(), p, 19)
		if err != nil {
			t.Fatal(err)
		}
		// $100.01 premiums divide to exact cents in both ledgers. Benefits
		// then pay the full first six months of care and expire in month 19.
		for i := 1; i <= 12; i++ {
			if rows[i].WorkingCareSpending.Required.Cents() != 5001 || rows[i].RetirementSpending.Required.Cents() != 5000 {
				t.Fatal(i, rows[i])
			}
		}
		for i := 13; i <= 18; i++ {
			if rows[i].WorkingCareSpending.Required.Cents() != 0 || rows[i].RetirementSpending.Required.Cents() != 0 {
				t.Fatal(i, rows[i])
			}
		}
		if rows[19].WorkingCareSpending.Required.Cents() != 50000 || rows[19].RetirementSpending.Required.Cents() != 50000 {
			t.Fatal(rows[19])
		}
	}
}

func TestFullSurvivorElection(t *testing.T) {
	for _, full := range []bool{false, true} {
		p := retirementFixture(0, 0, 4800000, full)
		p.Years = 4
		p.LifeExpectancy = new(90.)
		p.Earners = []Earner{benefitEarner("A", 70, 65), benefitEarner("B", 68, 65)}
		p.SocialSecurity = []SocialSecurity{{EarnerIndex: new(Integer(0)), MonthlyAmount: USDFromCents(240000), StartAge: 67}, {EarnerIndex: new(Integer(1)), MonthlyAmount: USDFromCents(120000), StartAge: 67}}
		e := &SurvivorElection{EarnerIndex: 1, StartAge: 70, MonthlyEntitlement: USDFromCents(240000)}
		p.LifeEvents = []LifeEvent{{Type: LifeEventsTypeKindEarnerDeath, EarnerIndex: 0, Year: 1, Parameters: &LifeEventParameters{SSSurvivorElection: e, SurvivorSpendingFactor: new(1.)}}, {Type: LifeEventsTypeKindEarnerDeath, EarnerIndex: 1, Year: 3, Parameters: &LifeEventParameters{SSSurvivorAnnualBenefit: new(USD), SurvivorSpendingFactor: new(1.)}}}
		rows, err := Forecast(t.Context(), p, 37)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range []struct {
			month  int
			amount int64
		}{{12, 360000}, {13, 120000}, {24, 120000}, {25, 240000}, {36, 240000}, {37, 0}} {
			if got := rows[w.month].RetirementSpending.Funded.Cents(); got != w.amount {
				t.Fatalf("full=%v month %d got %d want %d", full, w.month, got, w.amount)
			}
		}
		missing := p
		missing.LifeEvents = append([]LifeEvent(nil), p.LifeEvents...)
		missing.LifeEvents[0].Parameters = nil
		c, err := ComparePlans(t.Context(), missing, p)
		if err != nil || !c.Baseline.MissingSurvivorElection || c.Alternative.MissingSurvivorElection {
			t.Fatal(c, err)
		}
		p.LifeEvents[0].Parameters.SSSurvivorAnnualBenefit = new(USD)
		if _, err := Forecast(t.Context(), p, 12); err == nil {
			t.Fatal("accepted both survivor representations")
		}
	}
}
