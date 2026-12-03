package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestWorkplaceRothPayoutsBothForecastCommands(t *testing.T) {
	c := isolatedCLI(t)
	path := filepath.Join("..", "..", "examples", "workplace-roth-payouts.json")
	var months []struct {
		Cash     planning.USD
		Benefits struct {
			Accounts []struct {
				Balance, Taxable, Tax, Penalty, CashChange, Required planning.USD
				DesignatedRoth                                       struct {
					RemainingBasis planning.USD
					Payout         struct {
						Gross, BasisReturned, TaxableEarnings, AdditionalTax planning.USD
					}
				}
			}
		}
	}
	raw := operationResult(t, c, "", "ops", "forecast", path)
	if err := json.Unmarshal(raw, &months); err != nil || len(months) < 3 {
		t.Fatalf("decode monthly example: %v (%d rows)", err, len(months))
	}
	for index := 1; index <= 2; index++ {
		if len(months[index].Benefits.Accounts) != 1 {
			t.Fatalf("month %d: %d accounts", index, len(months[index].Benefits.Accounts))
		}
		account := months[index].Benefits.Accounts[0]
		roth := account.DesignatedRoth
		payout := roth.Payout
		if payout.Gross.Cents() != 100000 || payout.BasisReturned.Cents() != 80000 ||
			payout.TaxableEarnings.Cents() != 20000 || payout.AdditionalTax.Cents() != 2000 ||
			account.Taxable.Cents() != 20000 || account.Tax.Cents() != 2400 ||
			account.Penalty.Cents() != 2000 || account.CashChange.Cents() != 95600 || account.Required.Cents() != 0 ||
			account.Balance.Cents() != 1000000-int64(index)*100000 || roth.RemainingBasis.Cents() != 800000-int64(index)*80000 {
			t.Fatalf("month %d: %+v", index, account)
		}
		if months[index].Cash.Cents()-months[0].Cash.Cents() != int64(index)*95600 {
			t.Fatalf("month %d cash %s (opening %s)", index, months[index].Cash, months[0].Cash)
		}
	}

	// Passing the example's explicit "months" to Invest requests its monthly summary.
	// A bare plan exercises the ordinary annual report for the same two payments.
	monthlyInvest := workplaceInvestSummary(t, operationResult(t, c, "", "invest", "forecast", path))
	if len(monthlyInvest) != 13 || monthlyInvest[1].Accounts[0].CashChange != 956 ||
		monthlyInvest[2].Accounts[0].CashChange != 956 || monthlyInvest[2].Accounts[0].Balance != 8000 {
		t.Fatalf("Invest monthly summary did not reproduce both cash payments: %+v", monthlyInvest)
	}
	bare, err := json.Marshal(workplaceCashPlan(t))
	if err != nil {
		t.Fatal(err)
	}
	annual := workplaceInvestSummary(t, operationResult(t, c, string(bare), "invest", "forecast", "-"))
	firstYear := annual[1].Accounts[0]
	if firstYear.Balance != 8000 || firstYear.Taxable != 400 || firstYear.Tax != 48 ||
		firstYear.Penalty != 40 || firstYear.CashChange != 1912 || firstYear.Required != 0 {
		t.Fatalf("first year: %+v", firstYear)
	}
}

type workplaceInvestPeriod struct {
	Accounts []struct{ Balance, Taxable, Tax, Penalty, CashChange, Required float64 } `json:"benefitAccounts"`
}

func workplaceInvestSummary(t *testing.T, raw json.RawMessage) []workplaceInvestPeriod {
	t.Helper()
	summary := field[[]workplaceInvestPeriod](t, field[json.RawMessage](t, raw, "data"), "summary")
	if len(summary) < 2 {
		t.Fatalf("missing Invest summary: %s", raw)
	}
	for _, row := range summary {
		if len(row.Accounts) != 1 {
			t.Fatalf("expected one workplace account in each summary row: %+v", row)
		}
	}
	return summary
}

func workplaceCashPlan(t *testing.T) planning.Plan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "examples", "workplace-roth-payouts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var request struct{ Plan planning.Plan }
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	return request.Plan
}

func inheritedWorkplaceCashPlan(t *testing.T, firstYear int) planning.Plan {
	t.Helper()
	plan := workplaceCashPlan(t)
	account := &plan.HouseholdBenefits.Accounts[0]
	account.ID, account.OwnerID, account.BirthDate = "inherited-work", "Sam", "1990-01-01"
	account.SeparationYear = nil
	account.DesignatedRoth.FirstContributionYear = new(planning.Integer(firstYear))
	account.DesignatedRoth.Beneficiary = &planning.WorkplaceRothBeneficiary{
		ParticipantID: "Pat", ParticipantBirthDate: "1960-01-01", DeathDate: "2025-12-02",
		RecipientClass: "individual", PlanAtDeath: "all_roth", Election: "ten_year",
	}
	account.Events = account.Events[:1]
	account.Events[0].RothCashPayout.PlanAccess = "beneficiary"
	return plan
}

func TestWorkplaceRothBeneficiaryPublicPayout(t *testing.T) {
	c := isolatedCLI(t)
	for _, tc := range []struct {
		firstYear         int
		income, tax, cash int64
	}{{2024, 20000, 2400, 97600}, {2021, 0, 0, 100000}} {
		plan := inheritedWorkplaceCashPlan(t, tc.firstYear)
		body, err := json.Marshal(map[string]any{"plan": plan, "months": 120})
		if err != nil {
			t.Fatal(err)
		}
		var rows []planning.MonthBalance
		if err := json.Unmarshal(operationResult(t, c, string(body), "ops", "forecast"), &rows); err != nil || len(rows) != 121 {
			t.Fatalf("beneficiary monthly report: %v (%d months)", err, len(rows))
		}
		jan := rows[1].Benefits.Accounts[0]
		if jan.Taxable.Cents() != tc.income || jan.Tax.Cents() != tc.tax || jan.Penalty.Cents() != 0 || jan.Required.Cents() != 0 ||
			jan.CashChange.Cents() != tc.cash || jan.Balance.Cents() != 900000 {
			t.Fatalf("beneficiary clock %d: January %+v", tc.firstYear, jan)
		}
		if rows[119].Benefits.Accounts[0].Balance.Cents() != 900000 || rows[120].Benefits.Accounts[0].Balance.Cents() != 0 ||
			rows[120].Benefits.Accounts[0].CashChange.Cents() != 900000 {
			t.Fatalf("beneficiary clock %d deadline: November %+v, December %+v", tc.firstYear, rows[119].Benefits, rows[120].Benefits)
		}
		bare, err := json.Marshal(plan)
		if err != nil {
			t.Fatal(err)
		}
		annual := workplaceInvestSummary(t, operationResult(t, c, string(bare), "invest", "forecast", "-"))
		if len(annual) < 11 {
			t.Fatalf("beneficiary annual report ended after %d rows", len(annual))
		}
		first := annual[1].Accounts[0]
		if first.Taxable != float64(tc.income)/100 || first.Tax != float64(tc.tax)/100 || first.Penalty != 0 ||
			first.Required != 0 || first.CashChange != float64(tc.cash)/100 || annual[10].Accounts[0].Balance != 0 {
			t.Fatalf("beneficiary clock %d annual report: %+v", tc.firstYear, first)
		}
	}
}

func TestWorkplaceRothPayoutCommandsRejectIncompleteHistory(t *testing.T) {
	c := isolatedCLI(t)
	for _, name := range []string{"basis", "contribution year", "death"} {
		t.Run(name, func(t *testing.T) {
			plan := workplaceCashPlan(t)
			switch name {
			case "basis":
				plan.HouseholdBenefits.Accounts[0].DesignatedRoth.OpeningBasis = nil
			case "contribution year":
				plan.HouseholdBenefits.Accounts[0].DesignatedRoth.FirstContributionYear = nil
			case "death":
				plan = inheritedWorkplaceCashPlan(t, 2024)
				plan.HouseholdBenefits.Accounts[0].DesignatedRoth.Beneficiary.DeathDate = "2026-03-04"
			}
			body, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			for _, group := range []string{"ops", "invest"} {
				out, callErr := c.call(string(body), "--json", group, "forecast", "-")
				var result envelope
				if err := json.Unmarshal([]byte(out), &result); err != nil || callErr == nil ||
					result.OK || result.Error == nil || result.Error.Code != "invalid_input" ||
					!strings.Contains(strings.ToLower(result.Error.Path+" "+result.Error.Message), name) {
					t.Fatalf("%s accepted missing or impossible %s evidence or returned unrelated error: %s (%v)", group, name, out, callErr)
				}
			}
		})
	}
}

func TestWorkplaceRothPayoutPartialExceptionBothCommands(t *testing.T) {
	c := isolatedCLI(t)
	for _, code := range []string{"23", "10", "05"} {
		t.Run(code, func(t *testing.T) {
			plan := workplaceCashPlan(t)
			account := &plan.HouseholdBenefits.Accounts[0]
			account.Events = account.Events[:1]
			distribution := account.Events[0].RothCashPayout
			ex := &planning.WorkplaceRothException{Code: planning.WorkplaceRothExceptionCode(code), Amount: planning.USDFromCents(20000)}
			distribution.PenaltyException = ex
			wantPenalty, wantCash := int64(1000), int64(96600)
			switch code {
			case "23":
				ex.EligibleGross = new(planning.USDFromCents(50000))
				ex.VestedBalance = new(planning.USDFromCents(1000000))
				ex.EligibilityConfirmed = new(true)
				ex.EvidenceDate = new("2026-01-01")
			case "10":
				distribution.DirectLevyPayment = new(planning.USDFromCents(50000))
				wantCash -= 50000
			case "05":
				wantPenalty, wantCash = 0, 97600
			}
			body, err := json.Marshal(map[string]any{"plan": plan, "months": 1})
			if err != nil {
				t.Fatal(err)
			}
			var months []planning.MonthBalance
			if err := json.Unmarshal(operationResult(t, c, string(body), "ops", "forecast"), &months); err != nil || len(months) != 2 {
				t.Fatalf("ops forecast: %v", err)
			}
			jan := months[1].Benefits.Accounts[0]
			if jan.Tax.Cents() != 2400 || jan.Penalty.Cents() != wantPenalty || jan.CashChange.Cents() != wantCash ||
				months[1].Cash.Cents()-months[0].Cash.Cents() != wantCash {
				t.Fatalf("ops %s: %+v", code, jan)
			}
			report := workplaceInvestSummary(t, operationResult(t, c, string(body), "invest", "forecast", "-"))
			out := report[1].Accounts[0]
			if out.Tax != 24 || out.Penalty != float64(wantPenalty)/100 || out.CashChange != float64(wantCash)/100 {
				t.Fatalf("invest %s: %+v", code, out)
			}
		})
	}
}
