package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func spousalHSAPlan(t *testing.T) planning.Plan {
	t.Helper()
	b, err := os.ReadFile("../../examples/spousal-hsa.json")
	if err != nil {
		t.Fatal(err)
	}
	var q struct{ Plan planning.Plan }
	if err := json.Unmarshal(b, &q); err != nil {
		t.Fatal(err)
	}
	return q.Plan
}

func TestSpousalHSAFundingAndReplay(t *testing.T) {
	p := spousalHSAPlan(t)
	cfg := p.HouseholdBenefits
	allocation := cfg.SpousalHSAAllocation
	allocation.FirstSpouseFamilyShare = new(planning.USDFromCents(600000))
	first := &cfg.Accounts[0]
	first.BirthDate = "1971-12-31"
	first.Events[0].Employee = new(planning.USDFromCents(580000))
	first.Events[0].Employer = new(planning.USDFromCents(100000))
	cfg.Accounts[1].Events[0].Employee = new(planning.USDFromCents(275000))
	third := *first
	third.ID = "older-avery-hsa"
	third.Events = []planning.BenefitAccountEvent{{Year: 2026, Month: 2, Employee: new(planning.USDFromCents(20000))}}
	cfg.Accounts = append(cfg.Accounts, third)
	rows, err := planning.Forecast(t.Context(), p, 13)
	if err != nil {
		t.Fatal(err)
	}
	jan, feb := rows[1], rows[2]
	if jan.Cash.Cents() != 9145000 || feb.Cash.Cents() != 9125000 ||
		len(rows[0].Benefits.HSAContributionRoom) != 2 || len(rows[13].Benefits.HSAContributionRoom) != 0 ||
		jan.Benefits.HSAContributionRoom[0].Limit.Cents() != 700000 || jan.Benefits.HSAContributionRoom[0].Remaining.Cents() != 20000 ||
		feb.Benefits.HSAContributionRoom[0].Contributed.Cents() != 700000 || feb.Benefits.HSAContributionRoom[1].Contributed.Cents() != 275000 ||
		feb.Benefits.Accounts[2].Balance.Cents() != 20000 || feb.NetWorth.Cents() != 10100000 {
		t.Fatal(jan.Benefits, jan.Cash, feb.Benefits, feb.NetWorth)
	}
	c := isolatedCLI(t)
	body, err := json.Marshal(map[string]any{"scenario": "spousal-hsas", "plan": p})
	if err != nil {
		t.Fatal(err)
	}
	operationResult(t, c, string(body), "ops", "create-scenario")
	receipt := operationResult(t, c, `{"scenario":"spousal-hsas","months":13}`, "ops", "saved-forecast-receipt")
	var replay []planning.MonthBalance
	if err = json.Unmarshal(operationResult(t, c, string(receipt), "ops", "replay-forecast"), &replay); err != nil || !slices.EqualFunc(rows, replay, planning.MonthBalance.Equal) {
		t.Fatal("saved HSA replay mismatch", err)
	}
}

func TestSpousalHSAMonthsAndRounding(t *testing.T) {
	p := spousalHSAPlan(t)
	cfg := p.HouseholdBenefits
	h := cfg.SpousalHSAAllocation
	// One jointly eligible month yields 8750/24 each. Only the first
	// spouse gets the additional 1000/12 for turning 55 by year end.
	cfg.Accounts[0].BirthDate = "1971-12-31"
	cfg.Accounts[1].BirthDate = "1972-01-02"
	for i := range h.Spouses {
		h.Spouses[i].Coverage = []planning.HSACoveragePeriod{{StartMonth: 1, EndMonth: 1, Coverage: "family"}, {StartMonth: 2, EndMonth: 12, Coverage: "medicare"}}
	}
	cfg.Accounts[0].Events[0].Month = 11
	cfg.Accounts[1].Events[0].Month = 11
	cfg.Accounts[0].Events[0].Employee = new(planning.USDFromCents(44791))
	cfg.Accounts[1].Events[0].Employee = new(planning.USDFromCents(36458))
	rows, err := planning.Forecast(t.Context(), p, 12)
	if err != nil {
		t.Fatal(err)
	}
	r := rows[11].Benefits.HSAContributionRoom
	if r[0].Limit.Cents() != 44791 || r[1].Limit.Cents() != 36458 || r[0].Remaining.Cents() != 0 ||
		rows[10].Benefits.HSAContributionRoom[0].Contributed.Cents() != 0 {
		t.Fatal(r)
	}
	cfg.Accounts[0].Events[0].Employee = new(planning.USDFromCents(44792))
	if _, err = planning.Forecast(t.Context(), p, 12); err == nil || !strings.Contains(err.Error(), "$447.91") {
		t.Fatal(err)
	}
}

func TestSpousalHSARejectsInvalidElections(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		change     func(*planning.HouseholdBenefits)
	}{
		{"extra-cent", "annual owner limit", func(h *planning.HouseholdBenefits) { h.Accounts[1].Events[0].Employer = new(planning.USDFromCents(1)) }},
		{"wrong-owner-catchup", "annual owner limit", func(h *planning.HouseholdBenefits) {
			h.Accounts[0].BirthDate = "1971-12-31"
			h.Accounts[1].Events[0].Employee = new(planning.USDFromCents(537500))
		}},
		{"excess-split", "firstSpouseFamilyShare", func(h *planning.HouseholdBenefits) {
			h.SpousalHSAAllocation.FirstSpouseFamilyShare = new(planning.USDFromCents(875001))
		}},
		{"duplicate", "ownerId", func(h *planning.HouseholdBenefits) {
			h.SpousalHSAAllocation.Spouses[1].OwnerID = h.SpousalHSAAllocation.Spouses[0].OwnerID
		}},
		{"unlisted", "ownerId", func(h *planning.HouseholdBenefits) { h.SpousalHSAAllocation.Spouses[1].OwnerID = "Someone else" }},
		{"uncovered-month", "month 12", func(h *planning.HouseholdBenefits) { h.SpousalHSAAllocation.Spouses[0].Coverage[0].EndMonth = 11 }},
		{"overlap", "overlap", func(h *planning.HouseholdBenefits) {
			s := &h.SpousalHSAAllocation.Spouses[0]
			s.Coverage = append(s.Coverage, s.Coverage[0])
		}},
		{"medicare", "annual owner limit", func(h *planning.HouseholdBenefits) {
			h.SpousalHSAAllocation.Spouses[1].Coverage[0].Coverage = "medicare"
		}},
		{"contradictory-count", "eligibleMonths", func(h *planning.HouseholdBenefits) { h.Accounts[1].EligibleMonths = new(planning.Integer(10)) }},
		{"future-year", "year", func(h *planning.HouseholdBenefits) { h.SpousalHSAAllocation.Year = 2027 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := spousalHSAPlan(t)
			tc.change(p.HouseholdBenefits)
			_, err := planning.Forecast(t.Context(), p, 1)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %s, got %v", tc.want, err)
			}
			if tc.name == "extra-cent" {
				c := isolatedCLI(t)
				body, _ := json.Marshal(map[string]any{"plan": p, "months": 1})
				out, err := c.call(string(body), "--json", "ops", "forecast")
				if err == nil || !strings.Contains(out, `"code":"invalid_input"`) || !strings.Contains(out, `"pointer":"/plan/householdBenefits/spousalHsaAllocation"`) {
					t.Fatal(out, err)
				}
			}
		})
	}
}
