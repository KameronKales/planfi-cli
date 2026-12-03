package planning_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func workplaceExceptionPlan(t *testing.T, code string) planning.Plan {
	t.Helper()
	p := participantCashPlan(t)
	a := &p.HouseholdBenefits.Accounts[0]
	a.Events = a.Events[:1]
	distribution := a.Events[0].RothCashPayout
	exception := &planning.WorkplaceRothException{
		Code:   planning.WorkplaceRothExceptionCode(code),
		Amount: planning.USDFromCents(10000),
	}
	distribution.PenaltyException = exception
	if code == "10" {
		distribution.DirectLevyPayment = new(planning.USDFromCents(50000))
	}
	if code == "05" || code == "10" {
		return p
	}
	// $500 of the $1,000 payout qualifies. With 20% taxable earnings, that
	// portion contains $100 of taxable dollars eligible for the exception.
	exception.EligibleGross = new(planning.USDFromCents(50000))
	exception.EligibilityConfirmed = new(true)
	exception.EvidenceDate = new("2026-01-01")
	switch code {
	case "19", "qualified_disaster_full_current_year":
		exception.EventID = new("verified-event")
	case "22", "23", "qualified_long_term_care":
		exception.VestedBalance = new(planning.USDFromCents(1000000))
	}
	return p
}

func TestWorkplacePayoutDocumentedExceptions(t *testing.T) {
	for _, code := range []string{"05", "10", "02", "11", "19", "20", "22", "23", "qualified_long_term_care", "qualified_disaster_full_current_year"} {
		t.Run(code, func(t *testing.T) {
			p := workplaceExceptionPlan(t, code)
			rows, err := planning.Forecast(t.Context(), p, 1)
			if err != nil {
				t.Fatal(err)
			}
			jan := rows[1].Benefits.Accounts[0]
			payment := jan.DesignatedRoth.Payout
			var levy int64
			if code == "10" {
				levy = 50000
			}
			if payment.Gross.Cents() != 100000 || payment.BasisReturned.Cents() != 80000 ||
				payment.TaxableEarnings.Cents() != 20000 || payment.QualifiedAmount.Cents() != 0 ||
				payment.PenaltyExempt.Cents() != 10000 || payment.AdditionalTax.Cents() != 1000 ||
				payment.PaidToIRS.Cents() != levy || payment.PaidToRecipient.Cents() != 100000-levy ||
				jan.Tax.Cents() != 2400 || jan.Penalty.Cents() != 1000 || jan.Taxable.Cents() != 20000 ||
				jan.CashChange.Cents() != 96600-levy || rows[1].Cash.Cents()-rows[0].Cash.Cents() != 96600-levy {
				t.Fatalf("code %s account %+v payout %+v household cash %s", code, jan, payment, rows[1].Cash)
			}
		})
	}
}

func TestWorkplacePayoutExceptionEvidence(t *testing.T) {
	type election = planning.WorkplaceRothException
	for _, tc := range []struct {
		name, code string
		change     func(*election)
	}{
		{"absent evidence date", "11", func(e *election) { e.EvidenceDate = nil }},
		{"terminal certification after distribution", "20", func(e *election) { e.EvidenceDate = new("2026-02-01") }},
		{"SEPP predates separation", "02", func(e *election) { e.EvidenceDate = new("2024-12-31") }},
		{"eligibility unconfirmed", "20", func(e *election) { e.EligibilityConfirmed = new(false) }},
		{"birth outside one year", "19", func(e *election) { e.EvidenceDate = new("2025-01-31") }},
		{"abuse outside one year", "22", func(e *election) { e.EvidenceDate = new("2025-01-31") }},
		{"missing child identifier", "19", func(e *election) { e.EventID = nil }},
		{"missing disaster identifier", "qualified_disaster_full_current_year", func(e *election) { e.EventID = nil }},
		{"missing vested value", "23", func(e *election) { e.VestedBalance = nil }},
		{"exempt taxable amount above eligible gross", "11", func(e *election) { e.EligibleGross = new(planning.USDFromCents(9999)) }},
		{"medical with unrelated vested value", "05", func(e *election) { e.VestedBalance = new(planning.USDFromCents(100000)) }},
		{"levy above amount directly paid", "10", func(e *election) { e.Amount = planning.USDFromCents(50001) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := workplaceExceptionPlan(t, tc.code)
			tc.change(p.HouseholdBenefits.Accounts[0].Events[0].RothCashPayout.PenaltyException)
			_, err := planning.Forecast(t.Context(), p, 1)
			if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "penaltyException") {
				t.Fatalf("expected a field error for this exception, got %v", err)
			}
		})
	}
}

func TestWorkplacePayoutExceptionGrossCaps(t *testing.T) {
	for _, tc := range []struct {
		name, code      string
		year            int
		maximum, vested int64
	}{
		{"per child", "19", 2026, 500000, 0},
		{"half the vested balance rounded down", "22", 2026, 49999, 99999},
		{"2026 domestic-abuse cap", "22", 2026, 1050000, 3000000},
		{"cash above vested floor", "23", 2026, 49999, 149999},
		{"emergency annual cap", "23", 2026, 100000, 3000000},
		{"one tenth of the vested balance", "qualified_long_term_care", 2026, 49999, 499999},
		{"2026 qualified care cap", "qualified_long_term_care", 2026, 260000, 3000000},
		{"per disaster", "qualified_disaster_full_current_year", 2026, 2200000, 0},
		{"2027 domestic-abuse cap", "22", 2027, 1090000, 3000000},
		{"2027 qualified care cap", "qualified_long_term_care", 2027, 270000, 3000000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := workplaceExceptionPlan(t, tc.code)
			a := &p.HouseholdBenefits.Accounts[0]
			p.HouseholdBenefits.FirstCalendarYear = planning.Integer(tc.year)
			a.Events[0].Year = planning.Integer(tc.year)
			a.OpeningBalance = planning.USDFromCents(3000000)
			a.DesignatedRoth.OpeningBalance = a.OpeningBalance
			distribution := a.Events[0].RothCashPayout
			distribution.Amount = planning.USDFromCents(tc.maximum + 1)
			ex := distribution.PenaltyException
			if tc.year == 2027 {
				ex.EvidenceDate = new("2027-01-01")
			}
			ex.EligibleGross = new(planning.USDFromCents(tc.maximum))
			if tc.vested > 0 {
				ex.VestedBalance = new(planning.USDFromCents(tc.vested))
			}
			if _, err := planning.Forecast(t.Context(), p, 1); err != nil {
				t.Fatalf("cap should qualify: %v", err)
			}
			ex.EligibleGross = new(planning.USDFromCents(tc.maximum + 1))
			_, err := planning.Forecast(t.Context(), p, 1)
			if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "eligibleGross") {
				t.Fatalf("one cent above cap: %v", err)
			}
		})
	}
}

func TestWorkplacePayoutEmergencyAcrossPlans(t *testing.T) {
	p := workplaceExceptionPlan(t, "23")
	second := workplaceExceptionPlan(t, "23").HouseholdBenefits.Accounts[0]
	second.ID, second.Employer = "second-plan", new("Other Sponsor")
	p.HouseholdBenefits.Accounts = append(p.HouseholdBenefits.Accounts, second)
	_, err := planning.Forecast(t.Context(), p, 1)
	if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "one emergency") {
		t.Fatalf("two emergency distributions by one participant: %v", err)
	}
	p.HouseholdBenefits.Accounts[1].OwnerID = "Finch"
	rows, err := planning.Forecast(t.Context(), p, 1)
	if err != nil {
		t.Fatalf("independently eligible participants: %v", err)
	}
	if rows[1].Cash.Cents()-rows[0].Cash.Cents() != 193200 {
		t.Fatalf("independent household cash: %s", rows[1].Cash)
	}
}

func TestWorkplacePayoutRepeatEmergencyEvidence(t *testing.T) {
	for _, tc := range []struct {
		year                      int
		repaid, newPlan, eligible bool
	}{{2027, false, false, false}, {2027, true, false, true}, {2027, false, true, true},
		{2029, false, false, false}, {2030, false, false, true}} {
		p := workplaceExceptionPlan(t, "23")
		first := &p.HouseholdBenefits.Accounts[0]
		second := workplaceExceptionPlan(t, "23").HouseholdBenefits.Accounts[0]
		second.Events[0].Year = planning.Integer(tc.year)
		ex := second.Events[0].RothCashPayout.PenaltyException
		ex.EvidenceDate = new(fmt.Sprintf("%d-01-01", tc.year))
		if tc.repaid {
			ex.InterveningRepaymentOrContributionsConfirmed = new(true)
		}
		payer := 0
		if tc.newPlan {
			second.ID, second.Employer = "second-emergency-plan", new("Second Sponsor")
			p.HouseholdBenefits.Accounts = append(p.HouseholdBenefits.Accounts, second)
			payer = 1
		} else {
			first.Events = append(first.Events, second.Events[0])
		}
		rows, err := planning.Forecast(t.Context(), p, (tc.year-2026)*12+1)
		if !tc.eligible {
			if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "interveningRepaymentOrContributionsConfirmed") {
				t.Fatalf("unrestored same-plan eligibility %d: %v", tc.year, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("eligible %d repaired %t different plan %t: %v", tc.year, tc.repaid, tc.newPlan, err)
		}
		if rows[len(rows)-1].Benefits.Accounts[payer].Penalty.Cents() != 1000 {
			t.Fatalf("independently eligible second payment %d: %+v", tc.year, rows[len(rows)-1].Benefits)
		}
	}
}

func TestWorkplacePayoutPlanVestedAggregateCaps(t *testing.T) {
	for _, tc := range []struct {
		code                            string
		firstAmount, atLimit, overLimit int64
	}{
		{"22", 400000, 100000, 400000},
		{"qualified_long_term_care", 75000, 25000, 75000},
	} {
		for _, secondAmount := range []int64{tc.atLimit, tc.overLimit} {
			p := workplaceExceptionPlan(t, tc.code)
			a := &p.HouseholdBenefits.Accounts[0]
			second := workplaceExceptionPlan(t, tc.code).HouseholdBenefits.Accounts[0].Events[0]
			second.Month = 2
			second.RothCashPayout.PenaltyException.EvidenceDate = new("2026-02-01")
			a.Events = append(a.Events, second)
			for j, amount := range []int64{tc.firstAmount, secondAmount} {
				dist := a.Events[j].RothCashPayout
				dist.Amount = planning.USDFromCents(amount)
				dist.PenaltyException.Amount = planning.USDFromCents(amount / 5)
				dist.PenaltyException.EligibleGross = new(planning.USDFromCents(amount))
				dist.PenaltyException.VestedBalance = new(planning.USDFromCents(1000000))
			}
			_, err := planning.Forecast(t.Context(), p, 2)
			if secondAmount == tc.atLimit {
				if err != nil {
					t.Fatalf("same-plan %s right at cap: %v", tc.code, err)
				}
			} else if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "eligibleGross") {
				t.Fatalf("same-plan %s exceeds vested cumulative cap: %v", tc.code, err)
			}
		}
	}
}

func TestWorkplacePayoutPartiallyEligibleGross(t *testing.T) {
	for _, code := range []string{"23", "10", "05"} {
		t.Run(code, func(t *testing.T) {
			p := workplaceExceptionPlan(t, code)
			ex := p.HouseholdBenefits.Accounts[0].Events[0].RothCashPayout.PenaltyException
			ex.Amount = planning.USDFromCents(20000)
			// $500 qualifying gross (or sent directly to the IRS) carries $100
			// of earnings. Medical relief uses the documented dollar amount.
			wantExempt, wantTax := int64(10000), int64(1000)
			if code == "05" {
				wantExempt, wantTax = 20000, 0
			}
			rows, err := planning.Forecast(t.Context(), p, 1)
			if err != nil {
				t.Fatal(err)
			}
			payment := rows[1].Benefits.Accounts[0].DesignatedRoth.Payout
			if payment.TaxableEarnings.Cents() != 20000 || payment.PenaltyExempt.Cents() != wantExempt || payment.AdditionalTax.Cents() != wantTax {
				t.Fatalf("qualified portion for code %s: %+v", code, payment)
			}
		})
	}
}

func TestWorkplacePartialRolloverException(t *testing.T) {
	m := planning.USDFromCents
	for _, tc := range []struct {
		confirmed *planning.USD
		credit    int64
		invalid   bool
	}{{nil, 30000, false}, {new(m(25000)), 35000, false}, {new(m(40001)), 0, true}} {
		p := workplaceExceptionPlan(t, "23")
		a := &p.HouseholdBenefits.Accounts[0]
		a.DesignatedRoth.InPlanRollovers = []planning.WorkplaceRothRolloverBasis{{Year: 2023, TaxableBasis: m(60000), NontaxableBasis: m(20000)}}
		ev := a.Events[0].RothCashPayout
		ev.RolloverSource = new(planning.WorkplaceRothPayoutSource("separate_rollover_account"))
		ev.PenaltyException.Amount = m(50000)
		ev.PenaltyException.EligibleRecaptureAmount = tc.confirmed
		rows, err := planning.Forecast(t.Context(), p, 1)
		if tc.invalid {
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("invalid attribution: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		got := rows[1].Benefits.Accounts[0].DesignatedRoth.Payout
		// $800 recovered basis contains $600 recapturable; at most $400 of it
		// fits outside the eligible slice. Its $100 of earnings are also exposed.
		if got.RecaptureAmount.Cents() != 60000 || got.PenaltyExempt.Cents() != tc.credit || got.AdditionalTax.Cents() != (80000-tc.credit)/10 {
			t.Fatal(tc, got)
		}
	}
}
