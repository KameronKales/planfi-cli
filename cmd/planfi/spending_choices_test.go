package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestSpendingChoicesCLI(t *testing.T) {
	for _, store := range []string{"sqlite", "postgres"} {
		t.Run(store, func(t *testing.T) {
			c := isolatedCLI(t)
			db := filepath.Join(c.dir, "choices.sqlite")
			if store == "postgres" {
				db = disposablePostgres(t)
			}
			call := func(op string, body any) json.RawMessage {
				t.Helper()
				b, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				var e envelope
				out := c.must(string(b), "--db", db, "--json", "ops", op)
				if err := json.Unmarshal([]byte(out), &e); err != nil || !e.OK {
					t.Fatal(out, err)
				}
				return e.Result
			}
			f := bankFixture[baselineFixture](t, "retirement-spending-baseline")
			f.Plan.Cash.InitialValue = planning.USDFromCents(1600000)
			f.Plan.Years = 2
			call("create-scenario", map[string]any{"scenario": "house", "plan": f.Plan})
			call("import-bank-statement", f.Statement)
			m := planning.USDFromCents
			q := planning.SpendingChoicesRequest{Scenario: "house", Months: 24, CashFloor: m(400000), AnnualSpending: []planning.USD{m(630000), m(600000), m(630000)}, ObservedBaseline: &f.Query}
			run := func() planning.SpendingChoicesResult {
				t.Helper()
				var r planning.SpendingChoicesResult
				if err := json.Unmarshal(call("compare-retirement-spending", q), &r); err != nil {
					t.Fatal(err)
				}
				return r
			}
			before := call("get-scenario", map[string]string{"scenario": "house"})
			incomplete := run()
			if incomplete.Status != "incomplete_baseline" || incomplete.HighestFeasible != nil || incomplete.ObservedBaseline == nil || incomplete.ObservedBaseline.Months[0].Coverage[0].Status != "missing-statement" || !incomplete.Choices[0].Feasible || len(incomplete.Choices) != 2 {
				t.Fatal(incomplete)
			}
			call("finish-bank-reconciliation", f.Closes[0])
			call("finish-bank-reconciliation", f.Closes[1])
			complete := run()
			if complete.Status != "complete" || complete.HighestFeasible == nil || *complete.HighestFeasible != m(600000) || complete.ObservedBaseline == nil || complete.ObservedBaseline.ObservedNet != m(105000) || len(complete.Choices) != 2 || !reflect.DeepEqual(complete.Choices[1].Sources, []string{"explicit", "observed_budget"}) {
				t.Fatal(complete)
			}
			if after := call("get-scenario", map[string]string{"scenario": "house"}); string(after) != string(before) {
				t.Fatal(string(before), string(after))
			}
			call("finish-bank-reconciliation", f.Closes[2])
			q.ObservedBaseline.FirstMonth = "2026-03"
			q.ObservedBaseline.LastMonth = "2026-03"
			zero := run()
			if zero.Status != "complete" || len(zero.Choices) != 3 || zero.Choices[0].AnnualSpending != m(0) || !reflect.DeepEqual(zero.Choices[0].Sources, []string{"observed_budget"}) {
				t.Fatal(zero)
			}
			// Link to the actual Budget and verify the same read also includes
			// freshly posted Budget opening cash rather than the editable plan's independent cash.
			opening := c.must(`{"as_of":"2026-03-01","cash_cents":1800000}`, "--db", db, "budget", "set-starting-cash", "-")
			call("use-budget-cash", planning.BudgetCashRequest{Scenario: "house", Action: planning.LinkBudgetCash, Revision: complete.Revision, Month: "opening"})
			linked := run()
			if linked.OpeningCash != m(1800000) || linked.ObservedBaseline.DesiredAnnualSpend == nil || linked.Revision != complete.Revision+1 {
				t.Fatal(linked)
			}
			var receipt struct{ Revision string }
			if err := json.Unmarshal([]byte(opening), &receipt); err != nil || receipt.Revision == "" {
				t.Fatal(opening, err)
			}
			c.must(`{"as_of":"2026-03-01","cash_cents":1799999,"revision":"`+receipt.Revision+`"}`, "--db", db, "budget", "set-starting-cash", "-")
			refreshed := run()
			if refreshed.OpeningCash != m(1799999) || refreshed.Revision != linked.Revision {
				t.Fatal(refreshed)
			}

		})
	}
}

func TestSpendingChoicesWireErrors(t *testing.T) {
	c := isolatedCLI(t)
	zero := `{"currency":"USD","amount":"0.00"}`
	negative := `{"currency":"USD","amount":"-0.01"}`
	prefix := `{"scenario":"house","months":1,"cashFloor":` + zero
	for _, tc := range []struct{ body, path string }{
		{prefix + `}`, "/annualSpending"},
		{prefix + `,"annualSpending":[]}`, "/annualSpending"},
		{prefix + `,"annualSpending":[` + strings.Repeat(zero+",", 32) + zero + `]}`, "/annualSpending"},
		{prefix + `,"annualSpending":[` + negative + `]}`, "/annualSpending/0"},
		{strings.Replace(prefix, zero, negative, 1) + `,"annualSpending":[` + zero + `]}`, "/cashFloor"},
		{prefix + `,"annualSpending":[` + zero + `],"observedBaseline":{"firstMonth":"2026-01","extra":true}}`, "/observedBaseline/extra"},
		{prefix + `,"annualSpending":[` + zero + `],"observedBaseline":{"firstMonth":"no","lastMonth":"2026-01","destinations":["a"],"categories":["b"]}}`, "/observedBaseline/firstMonth"},
	} {
		var got envelope
		out, err := c.call(tc.body, "--json", "ops", "compare-retirement-spending")
		if err == nil || json.Unmarshal([]byte(out), &got) != nil || got.OK || got.Error == nil || got.Error.Code != "invalid_input" || got.Error.Pointer != tc.path {
			t.Fatalf("wanted %s: %s (%v)", tc.path, out, err)
		}
	}
}
