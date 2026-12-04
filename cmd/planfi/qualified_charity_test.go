package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func qcdPlan(t *testing.T) planning.Plan {
	t.Helper()
	data, err := os.ReadFile("../../examples/qualified-charitable-distribution.json")
	if err != nil {
		t.Fatal(err)
	}
	var q struct{ Plan planning.Plan }
	if err = json.Unmarshal(data, &q); err != nil {
		t.Fatal(err)
	}
	return q.Plan
}

func TestQCDHouseholdThroughCLIAndReceipts(t *testing.T) {
	ctx := t.Context()
	p := qcdPlan(t)
	cash := func(rows []planning.MonthBalance, want int64) {
		t.Helper()
		if rows[12].Cash.Cents() != want || rows[12].RMD.AccountBalance.Cents() != 25500000 {
			t.Fatalf("cash %v, IRA %v", rows[12].Cash, rows[12].RMD.AccountBalance)
		}
	}
	rows, err := planning.Forecast(ctx, p, 12)
	if err != nil {
		t.Fatal(err)
	}
	cash(rows, 1182600)
	if rows[1].RMD.Gross.Cents() != 600000 || rows[1].RMD.QualifiedCharitablePayments[0].AppliedToRMD.Cents() != 400000 || rows[12].RMD.QualifiedCharitableYearMAGI.Cents() != 6100000 {
		t.Fatal(rows[1].RMD, rows[12].RMD)
	}
	q, err := json.Marshal(map[string]any{"plan": p, "months": 12})
	if err != nil {
		t.Fatal(err)
	}
	c := isolatedCLI(t)
	var cli []planning.MonthBalance
	if err = json.Unmarshal(operationResult(t, c, string(q), "ops", "forecast"), &cli); err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if !rows[i].Equal(cli[i]) {
			t.Fatal("CLI disagrees with Go", i)
		}
	}
	db := filepath.Join(t.TempDir(), "home.sqlite")
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := h.CreateScenario(ctx, "gift", p)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	h, err = planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	receipt, err := h.ForecastWithReceipt(ctx, "gift", 12)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.EditScenario(ctx, "gift", created.Revision, "householdRmd.qualifiedCharitableDistributions", []planning.QualifiedCharitableDistribution{}); err != nil {
		t.Fatal(err)
	}
	edited, err := h.ExtractScenario(ctx, "gift")
	if err != nil {
		t.Fatal(err)
	}
	without, err := planning.Forecast(ctx, edited, 12)
	if err != nil {
		t.Fatal(err)
	}
	cash(without, 1534600)
	replay, err := planning.ReplayForecast(ctx, receipt)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if !rows[i].Equal(replay[i]) {
			t.Fatal("replay month", i)
		}
	}
}

func TestQCDTimingAndLimits(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name, date                                                  string
		amount, opening, paid, applied, beyond, unfunded, household int64
	}{
		{"before minimum", "2026-01-01", 400000, 26500000, 400000, 400000, 0, 0, 600000},
		{"already paid", "2026-01-02", 400000, 26500000, 400000, 0, 400000, 0, 1000000},
		{"more than minimum", "2026-01-01", 1200000, 26500000, 1200000, 1000000, 200000, 0, 0},
		{"funded cents", "2026-01-01", 400000, 30525, 30525, 1152, 29373, 369475, 0},
		{"annual limit inclusively", "2026-01-01", 11100000, 26500000, 11100000, 1000000, 10100000, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := qcdPlan(t)
			r := p.HouseholdRMD
			r.QualifiedCharitableDistributions[0].Date = tc.date
			r.QualifiedCharitableDistributions[0].Amount = planning.USDFromCents(tc.amount)
			r.Accounts[0].PriorDecemberBalance = planning.USDFromCents(tc.opening)
			rows, err := planning.Forecast(ctx, p, 1)
			if err != nil {
				t.Fatal(err)
			}
			f := rows[1].RMD
			g := f.QualifiedCharitablePayments[0]
			if g.PaidToCharity.Cents() != tc.paid || g.AppliedToRMD.Cents() != tc.applied || g.BeyondRMD.Cents() != tc.beyond || g.Unfunded.Cents() != tc.unfunded || f.Gross.Cents() != tc.household {
				t.Fatal(f.Gross, g)
			}
		})
	}
	p := qcdPlan(t)
	r := p.HouseholdRMD
	r.Accounts[0].DeferFirstRMD = new(true)
	r.QualifiedCharitableDistributions[0].Date = "2026-12-31"
	rows, err := planning.Forecast(ctx, p, 16)
	if err != nil {
		t.Fatal(err)
	}
	if rows[12].RMD.Obligations[0].Remaining.Cents() != 600000 || rows[16].RMD.Obligations[0].Applied.Cents() != 600000 {
		t.Fatal(rows[12].RMD, rows[16].RMD)
	}
	// Year-of-age alone would allow the June 30 payment, one day early.
	p = qcdPlan(t)
	r = p.HouseholdRMD
	r.Accounts[0].BirthYear = 1956
	r.QualifiedCharitableDistributions[0].OwnerBirthDate = "1956-01-01"
	r.QualifiedCharitableDistributions[0].Date = "2026-06-30"
	if _, err := planning.Forecast(ctx, p, 7); err == nil {
		t.Fatal("accepted before age 70½")
	}
	r.QualifiedCharitableDistributions[0].Date = "2026-07-01"
	rows, err = planning.Forecast(ctx, p, 7)
	if err != nil || rows[7].RMD.QualifiedCharitablePayments[0].BeyondRMD.Cents() != 400000 {
		t.Fatal(err)
	}
}

func TestQCDInvalidPolicies(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*planning.HouseholdRMD)
	}{
		{"wrong owner", func(r *planning.HouseholdRMD) { r.QualifiedCharitableDistributions[0].OwnerID = "another" }},
		{"unknown source", func(r *planning.HouseholdRMD) { r.QualifiedCharitableDistributions[0].SourceID = "roth" }},
		{"unsupported offset", func(r *planning.HouseholdRMD) {
			r.QualifiedCharitableDistributions[0].Qualification = "post_70_deductible_offset"
		}},
		{"future cap", func(r *planning.HouseholdRMD) { r.QualifiedCharitableDistributions[0].Date = "2027-01-01" }},
		{"mixed basis", func(r *planning.HouseholdRMD) {
			r.Accounts[0].OpeningNondeductibleBasis = new(planning.USDFromCents(100))
		}},
		{"two accounts one cap", func(r *planning.HouseholdRMD) {
			a := r.Accounts[0]
			a.ID = new("second")
			a.OpeningNondeductibleBasis = nil
			r.Accounts = append(r.Accounts, a)
			g := r.QualifiedCharitableDistributions[0]
			g.ID = "second gift"
			g.SourceID = *a.ID
			g.Amount = planning.USDFromCents(10700001)
			r.QualifiedCharitableDistributions = append(r.QualifiedCharitableDistributions, g)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := qcdPlan(t)
			tc.change(p.HouseholdRMD)
			if _, err := planning.Forecast(t.Context(), p, 12); err == nil {
				t.Fatal("accepted unsupported gift")
			}
		})
	}
}

func TestQCDMedicareCliff(t *testing.T) {
	p := qcdPlan(t)
	r := p.HouseholdRMD
	r.MedicareSurcharges = medicarePlan(t).HouseholdRMD.MedicareSurcharges
	r.OtherOrdinaryIncome = planning.USDFromCents(10600001)
	r.QualifiedCharitableDistributions[0].Amount = planning.USDFromCents(400001)
	for _, tc := range []struct {
		elected       bool
		magi, premium int64
	}{{true, 11200000, 0}, {false, 11600001, 9910}} {
		if !tc.elected {
			r.QualifiedCharitableDistributions = nil
		}
		rows, err := planning.Forecast(t.Context(), p, 25)
		if err != nil {
			t.Fatal(err)
		}
		if rows[25].MedicarePremiums.Beneficiaries[0].MAGI.Cents() != tc.magi || rows[25].MedicarePremiums.Due.Cents() != tc.premium {
			t.Fatal(rows[25].MedicarePremiums)
		}
	}
}
