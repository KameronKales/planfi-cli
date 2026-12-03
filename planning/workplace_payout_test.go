package planning_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func participantCashPlan(t *testing.T) planning.Plan {
	t.Helper()
	data, err := os.ReadFile("../examples/workplace-roth-payouts.json")
	if err != nil {
		t.Fatal(err)
	}
	var req struct{ Plan planning.Plan }
	if err = json.Unmarshal(data, &req); err != nil {
		t.Fatal(err)
	}
	return req.Plan
}

func TestWorkplaceRothParticipantPayout(t *testing.T) {
	for _, tc := range []struct {
		name                                                                   string
		basis, invested, payout, returned, earnings, penalty, tax, endingBasis int64
	}{
		{"ordinary", 800000, 1000000, 100000, 80000, 20000, 2000, 2400, 720000},
		{"no basis", 0, 1000000, 100000, 0, 100000, 10000, 12000, 0},
		{"loss", 1200000, 1000000, 100000, 100000, 0, 0, 0, 1100000},
		{"loss exhaustion", 1200000, 1000000, 1000000, 1000000, 0, 0, 0, 200000},
		{"fractional taxable cent", 1, 2, 1, 0, 1, 0, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := planning.USDFromCents
			p := participantCashPlan(t)
			a := &p.HouseholdBenefits.Accounts[0]
			a.Events = a.Events[:1]
			a.Events[0].RothCashPayout.Amount = m(tc.payout)
			a.OpeningBalance = m(tc.invested)
			a.DesignatedRoth.OpeningBalance = a.OpeningBalance
			a.DesignatedRoth.OpeningBasis = new(m(tc.basis))
			rows, err := planning.Forecast(t.Context(), p, 1)
			if err != nil {
				t.Fatal(err)
			}
			row := rows[1].Benefits.Accounts[0]
			r := row.DesignatedRoth
			f := r.Payout
			if row.Tax != m(tc.tax) || row.Penalty != m(tc.penalty) || row.Taxable != m(tc.earnings) || f.BasisReturned != m(tc.returned) || f.TaxableEarnings != m(tc.earnings) || f.AdditionalTax != row.Penalty || *r.RemainingBasis != m(tc.endingBasis) || r.Balance != m(tc.invested-tc.payout) || row.CashChange != m(tc.payout-tc.tax-tc.penalty) || *rows[0].Benefits.Accounts[0].DesignatedRoth.RemainingBasis != m(tc.basis) {
				t.Fatalf("account %+v; payout %+v; basis %v", row, f, r.RemainingBasis)
			}
		})
	}
}

func TestWorkplaceRothRecaptureFollowsSourceAndClock(t *testing.T) {
	for _, tc := range []struct {
		source             string
		year               int
		recapture, penalty int64
	}{
		{"pooled", 2023, 0, 2000}, {"separate_rollover_account", 2023, 80000, 10000}, {"separate_rollover_account", 2021, 0, 2000},
	} {
		m := planning.USDFromCents
		p := participantCashPlan(t)
		a := &p.HouseholdBenefits.Accounts[0]
		a.DesignatedRoth.FirstContributionYear = new(planning.Integer(2018))
		a.DesignatedRoth.InPlanRollovers = []planning.WorkplaceRothRolloverBasis{{Year: planning.Integer(tc.year), TaxableBasis: m(500000), NontaxableBasis: m(0)}}
		for i := range a.Events {
			a.Events[i].RothCashPayout.RolloverSource = new(planning.WorkplaceRothPayoutSource(tc.source))
		}
		rows, err := planning.Forecast(t.Context(), p, 2)
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 2; i++ {
			r := rows[i].Benefits.Accounts[0]
			if r.DesignatedRoth.Payout.RecaptureAmount != m(tc.recapture) || r.Penalty != m(tc.penalty) || r.Tax != m(2400) || r.Taxable != m(20000) {
				t.Fatal(tc, r, r.DesignatedRoth.Payout)
			}
		}
	}
}

func TestWorkplaceRothDisabilityAndSponsorSeparation(t *testing.T) {
	m := planning.USDFromCents
	p := participantCashPlan(t)
	a := &p.HouseholdBenefits.Accounts[0]
	a.OpeningBalance = m(2300000)
	a.DesignatedRoth.OpeningBalance = a.OpeningBalance
	a.DesignatedRoth.OpeningBasis = new(m(2185000))
	a.DesignatedRoth.FirstContributionYear = new(planning.Integer(2019))
	a.DesignatedRoth.DisabilityDate = new("2025-04-01")
	a.DesignatedRoth.DisabilityEndDate = new("2026-02-01")
	a.Events[0].RothCashPayout.Amount = m(1200000)
	a.Events[0].RothCashPayout.PlanAccess = "disability"
	rows, err := planning.Forecast(t.Context(), p, 2)
	if err != nil {
		t.Fatal(err)
	}
	r := rows[1].Benefits.Accounts[0]
	d := r.DesignatedRoth
	if r.Taxable != m(0) || r.Penalty != m(0) || d.Payout.BasisReturned != m(1140000) || d.Payout.QualifiedAmount != m(1200000) || *d.RemainingBasis != m(1045000) {
		t.Fatal(r, d, d.Payout)
	}
	r = rows[2].Benefits.Accounts[0]
	if r.Taxable != m(5000) || r.Penalty != m(500) {
		t.Fatal(r)
	}
	for _, tc := range []struct {
		y       int
		penalty int64
	}{{2020, 2000}, {2025, 0}} {
		p = participantCashPlan(t)
		a = &p.HouseholdBenefits.Accounts[0]
		a.BirthDate = "1970-12-31"
		a.SeparationYear = new(planning.Integer(tc.y))
		rows, err = planning.Forecast(t.Context(), p, 1)
		if err != nil {
			t.Fatal(err)
		}
		if row := rows[1].Benefits.Accounts[0]; row.Penalty != m(tc.penalty) || row.Taxable != m(20000) {
			t.Fatal(tc, row)
		}
	}
}

func TestWorkplaceRothMissingEvidence(t *testing.T) {
	for _, tc := range []struct {
		message string
		change  func(*planning.BenefitAccount)
	}{
		{"openingBasis", func(a *planning.BenefitAccount) { a.DesignatedRoth.OpeningBasis = nil }},
		{"first designated Roth", func(a *planning.BenefitAccount) { a.DesignatedRoth.FirstContributionYear = nil }},
		{"rollover history", func(a *planning.BenefitAccount) { a.DesignatedRoth.InPlanRollovers = nil }},
		{"separation from this sponsor", func(a *planning.BenefitAccount) {
			a.Employment = new(planning.HouseholdBenefitsAccountsEmploymentKind("current"))
			a.SeparationYear = nil
		}},
		{"age 59½", func(a *planning.BenefitAccount) { a.Events[0].RothCashPayout.PlanAccess = "age_59_half" }},
		{"disability", func(a *planning.BenefitAccount) { a.Events[0].RothCashPayout.PlanAccess = "disability" }},
		{"combine", func(a *planning.BenefitAccount) { a.Events[0].RothWithdrawal = new(planning.USDFromCents(1)) }},
	} {
		p := participantCashPlan(t)
		a := &p.HouseholdBenefits.Accounts[0]
		tc.change(a)
		if _, err := planning.Forecast(t.Context(), p, 2); err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Fatalf("want %q; got %v", tc.message, err)
		}
	}
}

func TestWorkplaceRothDepositChangesPayoutRatio(t *testing.T) {
	p := participantCashPlan(t)
	a := &p.HouseholdBenefits.Accounts[0]
	m := planning.USDFromCents
	a.Employment = new(planning.HouseholdBenefitsAccountsEmploymentKind("current"))
	a.SeparationYear = nil
	a.Compensation = new(m(10000000))
	a.AllowInService = new(true)
	a.Events[0].RothEmployee = new(m(100000))
	a.Events[0].RothCashPayout.PlanAccess = "hardship"
	a.Events[1].RothCashPayout.PlanAccess = "hardship"
	rows, err := planning.Forecast(t.Context(), p, 2)
	if err != nil {
		t.Fatal(err)
	}
	jan, feb := rows[1].Benefits.Accounts[0], rows[2].Benefits.Accounts[0]
	// $1,000 Roth employee money raises basis to $9,000 of $11,000.
	if jan.DesignatedRoth.Payout.BasisReturned != m(81818) || jan.Taxable != m(18182) || jan.CashChange != m(-4000) {
		t.Fatal(jan, jan.DesignatedRoth.Payout)
	}
	if *jan.DesignatedRoth.RemainingBasis != m(818182) || *feb.DesignatedRoth.RemainingBasis != m(736364) || feb.Taxable != m(18182) || jan.Balance != m(1000000) || feb.Balance != m(900000) {
		t.Fatal(jan, feb)
	}
}
