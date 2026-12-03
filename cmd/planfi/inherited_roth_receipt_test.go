package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func receiptExample(t *testing.T) planning.Plan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "examples", "inherited-roth-receipt.json"))
	if err != nil {
		t.Fatal(err)
	}
	var request struct{ Plan planning.Plan }
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	return request.Plan
}

func TestDatedInheritedRothCLIExample(t *testing.T) {
	c := isolatedCLI(t)
	path := filepath.Join("..", "..", "examples", "inherited-roth-receipt.json")
	var rows []planning.MonthBalance
	if err := json.Unmarshal(operationResult(t, c, "", "ops", "forecast", path), &rows); err != nil || len(rows) != 8 {
		t.Fatalf("monthly receipt example %d rows: %v", len(rows), err)
	}
	for m := 0; m < 6; m++ {
		if rows[m].Cash.Cents() != 0 || rows[m].NetWorth.Cents() != 0 || rows[m].Benefits.Accounts[0].Balance.Cents() != 0 {
			t.Fatalf("month %d already owns the inherited balance: %+v", m, rows[m])
		}
	}
	june := rows[6].Benefits.Accounts[0]
	transfer := june.DesignatedRoth.Beneficiary
	if transfer.ReceivedValue == nil || transfer.ReceivedValue.Cents() != 1000000 || transfer.ReceivedBasis == nil || transfer.ReceivedBasis.Cents() != 800000 {
		t.Fatalf("June trustee statement mismatch: %+v", transfer)
	}
	if june.Balance.Cents() != 1000000 || rows[6].NetWorth.Cents() != 1000000 || rows[6].Cash.Cents() != 0 || june.Taxable.Cents() != 0 || june.CashChange.Cents() != 0 {
		t.Fatalf("June receipt credited cash or income: %+v", rows[6])
	}
	july := rows[7].Benefits.Accounts[0]
	if july.Balance.Cents() != 900000 || rows[7].NetWorth.Cents() != 997600 || rows[7].Cash.Cents() != 97600 ||
		july.DesignatedRoth.Payout.BasisReturned.Cents() != 80000 || july.Taxable.Cents() != 20000 || july.Tax.Cents() != 2400 || july.Penalty.Cents() != 0 {
		t.Fatalf("post-receipt death payment: %+v", rows[7])
	}
	monthly := workplaceInvestSummary(t, operationResult(t, c, "", "invest", "forecast", path))
	if len(monthly) != 8 || monthly[5].Accounts[0].Balance != 0 || monthly[6].Accounts[0].Balance != 10000 ||
		monthly[6].Accounts[0].CashChange != 0 || monthly[7].Accounts[0].CashChange != 976 {
		t.Fatalf("Invest receipt timeline: %+v", monthly)
	}
	plan := receiptExample(t)
	body, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	annual := workplaceInvestSummary(t, operationResult(t, c, string(body), "invest", "forecast", "-"))
	a := annual[1].Accounts[0]
	if a.Balance != 9000 || a.CashChange != 976 || a.Tax != 24 || a.Taxable != 200 || a.Required != 0 {
		t.Fatalf("first annual beneficiary report: %+v", a)
	}
}

func TestDatedInheritedRothCLIRejectsConflicts(t *testing.T) {
	c := isolatedCLI(t)
	for _, tc := range []struct {
		name   string
		change func(*planning.BenefitAccount)
		key    string
	}{
		{"receipt before death", func(a *planning.BenefitAccount) { a.DesignatedRoth.Beneficiary.Receipt.Date = "2026-03-01" }, "receipt"},
		{"withdrawal before receipt", func(a *planning.BenefitAccount) { a.Events[0].Month = 5 }, "ownership"},
		{"already funded at opening", func(a *planning.BenefitAccount) {
			a.OpeningBalance = planning.USDFromCents(1000000)
			a.DesignatedRoth.OpeningBalance = a.OpeningBalance
		}, "receipt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := receiptExample(t)
			tc.change(&p.HouseholdBenefits.Accounts[0])
			raw, err := json.Marshal(map[string]any{"plan": p, "months": 7})
			if err != nil {
				t.Fatal(err)
			}
			for _, surface := range []string{"ops", "invest"} {
				out, callErr := c.call(string(raw), "--json", surface, "forecast", "-")
				var response envelope
				if err := json.Unmarshal([]byte(out), &response); err != nil || callErr == nil || response.OK || response.Error == nil ||
					response.Error.Code != "invalid_input" || !strings.Contains(strings.ToLower(response.Error.Message+" "+response.Error.Path), tc.key) {
					t.Fatalf("%s %s error: %s (%v)", surface, tc.name, out, callErr)
				}
			}
		})
	}
}

func administratorAccountPlan(t *testing.T, trust bool) planning.Plan {
	t.Helper()
	p := receiptExample(t)
	a := &p.HouseholdBenefits.Accounts[0]
	a.Events = nil
	a.OpeningBalance = planning.USDFromCents(1000000)
	r := a.DesignatedRoth
	r.OpeningBalance = a.OpeningBalance
	r.OpeningBasis = new(planning.USDFromCents(800000))
	b := r.Beneficiary
	b.Receipt = nil
	b.Election = "administrator_schedule"
	if trust {
		p.Years = 1
		a.OwnerID, a.BirthDate = "Elm Trust", b.ParticipantBirthDate
		b.DeathDate, b.RecipientClass = "2025-12-02", "trust"
		b.AdministratorSchedule = &planning.WorkplaceRothAdministratorSchedule{Rule: "life_expectancy", TaxRecipient: "fiduciary"}
		b.PlanAllocatedMinimums = []planning.WorkplaceRothAllocatedMinimum{{Year: 2026, Amount: planning.USDFromCents(25000)}}
	} else {
		p.Years = 6
		r.FirstContributionYear = new(planning.Integer(2018))
		b.DeathDate, b.RecipientClass = "2021-03-02", "successor"
		b.AdministratorSchedule = &planning.WorkplaceRothAdministratorSchedule{Rule: "original_ten_year", DeadlineYear: new(planning.Integer(2031)),
			TaxRecipient: "individual", PriorBeneficiaryID: new("First"), PriorBeneficiaryDeathDate: new("2025-12-15")}
		for year := 2026; year <= 2030; year++ {
			due := planning.WorkplaceRothAllocatedMinimum{Year: planning.Integer(year)}
			if year == 2026 {
				due.Amount = planning.USDFromCents(12500)
			}
			b.PlanAllocatedMinimums = append(b.PlanAllocatedMinimums, due)
		}
	}
	return p
}

func TestAdministratorRothSchedulesBothCLIReports(t *testing.T) {
	c := isolatedCLI(t)
	for _, trust := range []bool{true, false} {
		p := administratorAccountPlan(t, trust)
		months := int(p.Years) * 12
		body, err := json.Marshal(map[string]any{"plan": p, "months": months})
		if err != nil {
			t.Fatal(err)
		}
		var rows []planning.MonthBalance
		if err := json.Unmarshal(operationResult(t, c, string(body), "ops", "forecast"), &rows); err != nil || len(rows) != months+1 {
			t.Fatalf("schedule: %d months, %v", len(rows), err)
		}
		bare, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		annual := workplaceInvestSummary(t, operationResult(t, c, string(bare), "invest", "forecast", "-"))
		last := annual[len(annual)-1].Accounts[0]
		if trust {
			dec := rows[12].Benefits.Accounts[0]
			if dec.Taxable.Cents() != 5000 || dec.Tax.Cents() != 600 || dec.Penalty.Cents() != 0 || rows[12].Cash.Cents() != 24400 ||
				last.Balance != 9750 || last.CashChange != 244 || last.Tax != 6 {
				t.Fatalf("trust schedule: monthly %+v, annual %+v", dec, last)
			}
		} else if rows[12].Cash.Cents() != 12500 || rows[71].Benefits.Accounts[0].Balance.Cents() != 987500 ||
			rows[72].Cash.Cents() != 1000000 || last.Balance != 0 || last.CashChange != 9875 || last.Tax != 0 {
			t.Fatalf("successor original deadline: monthly %+v, annual %+v", rows[72], last)
		}
	}
}

func TestAdministratorRothScheduleErrorsBothCommands(t *testing.T) {
	c := isolatedCLI(t)
	for _, test := range []string{"reset to 2035", "missing explicit 2027 zero", "missing fiduciary tax recipient", "trust combined with personal income tax"} {
		t.Run(test, func(t *testing.T) {
			p := administratorAccountPlan(t, test == "missing fiduciary tax recipient" || test == "trust combined with personal income tax")
			b := p.HouseholdBenefits.Accounts[0].DesignatedRoth.Beneficiary
			expectedPath := "taxRecipient"
			switch test {
			case "reset to 2035":
				expectedPath = "deadlineYear"
				b.AdministratorSchedule.DeadlineYear = new(planning.Integer(2035))
			case "missing explicit 2027 zero":
				expectedPath = "planAllocatedMinimums"
				b.PlanAllocatedMinimums = append(b.PlanAllocatedMinimums[:1], b.PlanAllocatedMinimums[2:]...)
			case "missing fiduciary tax recipient":
				b.AdministratorSchedule.TaxRecipient = "individual"
			case "trust combined with personal income tax":
				data, err := os.ReadFile(filepath.Join("..", "..", "examples", "workplace-roth-tax.json"))
				if err != nil {
					t.Fatal(err)
				}
				var filing struct{ Plan planning.Plan }
				if err := json.Unmarshal(data, &filing); err != nil {
					t.Fatal(err)
				}
				p.HouseholdRMD = filing.Plan.HouseholdRMD
			}
			body, err := json.Marshal(map[string]any{"plan": p, "months": int(p.Years) * 12})
			if err != nil {
				t.Fatal(err)
			}
			for _, surface := range []string{"ops", "invest"} {
				out, err := c.call(string(body), "--json", surface, "forecast", "-")
				var response envelope
				if decode := json.Unmarshal([]byte(out), &response); decode != nil || err == nil || response.OK || response.Error == nil || response.Error.Code != "invalid_input" || !strings.HasSuffix(response.Error.Path, expectedPath) {
					t.Fatalf("%s %s: %s (%v)", test, surface, out, err)
				}
			}
		})
	}
}

func TestDatedInheritedRothDeathYearMinimumBothReports(t *testing.T) {
	c := isolatedCLI(t)
	p := receiptExample(t)
	p.Years = 1
	b := p.HouseholdBenefits.Accounts[0].DesignatedRoth.Beneficiary
	b.ParticipantBirthDate = "1944-01-01"
	b.PlanAtDeath = "mixed_after_rbd"
	b.RequiredBeginningDate = new("2015-04-01")
	for _, due := range []int64{0, 120000} {
		b.Receipt.DeathYearUnpaidMinimum = new(planning.USDFromCents(due))
		raw, err := json.Marshal(map[string]any{"plan": p, "months": 12})
		if err != nil {
			t.Fatal(err)
		}
		var rows []planning.MonthBalance
		if err := json.Unmarshal(operationResult(t, c, string(raw), "ops", "forecast"), &rows); err != nil || len(rows) != 13 {
			t.Fatalf("death-year rows: %v", err)
		}
		dec := rows[12].Benefits.Accounts[0].DesignatedRoth.Beneficiary
		if dec.DeathYearRequired == nil || dec.DeathYearRequired.Cents() != due || dec.DeathYearSatisfied == nil || dec.DeathYearSatisfied.Cents() != due ||
			dec.AnnualRequired.Cents() != 0 {
			t.Fatalf("death-year minimum %d December obligation %+v", due, dec)
		}
		wantCash := int64(97600)
		if due > 0 {
			wantCash = 117120
		}
		if rows[12].Cash.Cents() != wantCash {
			t.Fatalf("death-year minimum %d cash %s", due, rows[12].Cash)
		}
		bare, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		year := workplaceInvestSummary(t, operationResult(t, c, string(bare), "invest", "forecast", "-"))[1].Accounts[0]
		if year.CashChange != float64(wantCash)/100 {
			t.Fatalf("death-year %d annual cash actually paid %+v", due, year)
		}
	}
}
