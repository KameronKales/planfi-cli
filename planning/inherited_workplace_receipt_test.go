package planning_test

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func inheritedReceiptPlan(t *testing.T) planning.Plan {
	t.Helper()
	b, err := os.ReadFile("../examples/inherited-roth-receipt.json")
	if err != nil {
		t.Fatal(err)
	}
	var q struct{ Plan planning.Plan }
	if err = json.Unmarshal(b, &q); err != nil {
		t.Fatal(err)
	}
	return q.Plan
}

func TestInheritedWorkplaceReceipt(t *testing.T) {
	p := inheritedReceiptPlan(t)
	m := planning.USDFromCents
	a := &p.HouseholdBenefits.Accounts[0]
	a.DesignatedRoth.OpeningBasis = nil
	rows, err := planning.Forecast(t.Context(), p, 7)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= 5; i++ {
		r := rows[i]
		s := r.Benefits.Accounts[0].DesignatedRoth
		if r.NetWorth != m(0) || s.Balance != m(0) || *s.Beneficiary.ReceivedValue != m(0) || *s.RemainingBasis != m(0) {
			t.Fatalf("month %d %+v %+v", i, r, s)
		}
	}
	june := rows[6]
	account := june.Benefits.Accounts[0]
	if june.NetWorth != m(1000000) || june.Cash != m(0) || account.Taxable != m(0) || *account.DesignatedRoth.RemainingBasis != m(800000) || *account.DesignatedRoth.Beneficiary.ReceivedValue != m(1000000) || *account.DesignatedRoth.Beneficiary.ReceivedBasis != m(800000) {
		t.Fatal(june, account)
	}
	july := rows[7]
	account = july.Benefits.Accounts[0]
	if july.Cash != m(97600) || july.NetWorth != m(997600) || account.Penalty != m(0) || account.Taxable != m(20000) || account.Required != m(0) || *account.DesignatedRoth.RemainingBasis != m(720000) || *account.DesignatedRoth.Beneficiary.ReceivedValue != m(0) {
		t.Fatal(july, account)
	}
	a.AnnualReturn = math.Pow(1.01, 12) - 1
	a.Events = nil
	rows, err = planning.Forecast(t.Context(), p, 7)
	if err != nil {
		t.Fatal(err)
	}
	if rows[6].NetWorth != m(1000000) || rows[7].NetWorth != m(1010000) {
		t.Fatal(rows[6], rows[7])
	}
}

func TestInheritedWorkplaceReceiptUnpaidMinimum(t *testing.T) {
	p := inheritedReceiptPlan(t)
	a := &p.HouseholdBenefits.Accounts[0]
	b := a.DesignatedRoth.Beneficiary
	m := planning.USDFromCents
	b.PlanAtDeath = "mixed_after_rbd"
	b.Receipt.DeathYearUnpaidMinimum = new(m(250000))
	b.PlanAllocatedMinimums = []planning.WorkplaceRothAllocatedMinimum{{Year: 2027, Amount: m(40000)}}
	rows, err := planning.Forecast(t.Context(), p, 24)
	if err != nil {
		t.Fatal(err)
	}
	jul := rows[7].Benefits.Accounts[0]
	dec := rows[12].Benefits.Accounts[0]
	next := rows[24].Benefits.Accounts[0]
	if *jul.DesignatedRoth.Beneficiary.DeathYearSatisfied != m(100000) || *dec.DesignatedRoth.Beneficiary.DeathYearRequired != m(250000) || *dec.DesignatedRoth.Beneficiary.DeathYearSatisfied != m(250000) || dec.DesignatedRoth.Payout.Gross != m(150000) || dec.DesignatedRoth.Beneficiary.AnnualRequired != m(0) || dec.DesignatedRoth.Beneficiary.Satisfied != m(0) || dec.Required != m(0) {
		t.Fatal(jul, dec, dec.DesignatedRoth.Beneficiary)
	}
	if next.DesignatedRoth.Beneficiary.AnnualRequired != m(40000) || next.DesignatedRoth.Beneficiary.Satisfied != m(40000) || *next.DesignatedRoth.Beneficiary.DeathYearRequired != m(0) || next.DesignatedRoth.Payout.Gross != m(40000) {
		t.Fatal(next, next.DesignatedRoth.Beneficiary)
	}
}

func TestInheritedWorkplaceReceiptEvidence(t *testing.T) {
	m := planning.USDFromCents
	for _, tc := range []struct {
		name   string
		change func(*planning.BenefitAccount)
	}{
		{"opening already funded", func(a *planning.BenefitAccount) { a.OpeningBalance = m(1); a.DesignatedRoth.OpeningBalance = m(1) }},
		{"basis counted twice", func(a *planning.BenefitAccount) { a.DesignatedRoth.OpeningBasis = new(m(1)) }},
		{"before death", func(a *planning.BenefitAccount) { a.DesignatedRoth.Beneficiary.Receipt.Date = "2026-05-07" }},
		{"withdrawal before arrival", func(a *planning.BenefitAccount) { a.Events[0].Month = 5 }},
		{"unconfirmed post-RBD", func(a *planning.BenefitAccount) { a.DesignatedRoth.Beneficiary.PlanAtDeath = "mixed_after_rbd" }},
		{"spurious death-year RMD", func(a *planning.BenefitAccount) {
			a.DesignatedRoth.Beneficiary.Receipt.DeathYearUnpaidMinimum = new(m(0))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := inheritedReceiptPlan(t)
			tc.change(&p.HouseholdBenefits.Accounts[0])
			if _, err := planning.Forecast(t.Context(), p, 12); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("want input error, got %v", err)
			}
		})
	}
}

func TestInheritedWorkplaceReceiptAcceleratedDeathYearDeadline(t *testing.T) {
	m := planning.USDFromCents
	for _, participantMinimum := range []int64{0, 150000} {
		p := inheritedReceiptPlan(t)
		a := &p.HouseholdBenefits.Accounts[0]
		b := a.DesignatedRoth.Beneficiary
		b.RecipientClass = "trust"
		b.Election = "administrator_schedule"
		a.BirthDate = b.ParticipantBirthDate
		b.AdministratorSchedule = &planning.WorkplaceRothAdministratorSchedule{Rule: "original_ten_year", TaxRecipient: "fiduciary", DeadlineYear: new(planning.Integer(2026))}
		if participantMinimum > 0 {
			b.PlanAtDeath = "mixed_after_rbd"
			b.Receipt.DeathYearUnpaidMinimum = new(m(participantMinimum))
		}
		rows, err := planning.Forecast(t.Context(), p, 12)
		if err != nil {
			t.Fatal(err)
		}
		dec := rows[12].Benefits.Accounts[0]
		out := dec.DesignatedRoth.Beneficiary
		if dec.DesignatedRoth.Payout.Gross != m(900000) || dec.Balance != m(0) || dec.Required != m(0) || *out.DeathYearSatisfied != m(participantMinimum) || out.AnnualRequired != m(1000000-participantMinimum) || out.Satisfied != out.AnnualRequired || out.TaxRecipient != "fiduciary" || out.RecipientID != a.OwnerID {
			t.Fatalf("minimum %d account %+v, inherited %+v", participantMinimum, dec, out)
		}
	}
}
