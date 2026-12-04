package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func statePlan(t *testing.T) planning.Plan {
	t.Helper()
	raw, err := os.ReadFile("../../examples/workplace-state-move.json")
	if err != nil {
		t.Fatal(err)
	}
	var q struct{ Plan planning.Plan }
	if err = json.Unmarshal(raw, &q); err != nil {
		t.Fatal(err)
	}
	return q.Plan
}

func TestWorkplaceStateDomicileCashAndReplay(t *testing.T) {
	ctx := t.Context()
	cli := isolatedCLI(t)
	for _, tc := range []struct {
		state, date      string
		tax6, tax8, cash int64
	}{
		{"MA", "2026-07-01", 10000, 0, 1575000}, {"MA", "", 10000, 90000, 1485000}, {"FL", "", 0, 0, 1585000},
		{"MA", "2026-06-30", 0, 0, 1585000}, {"MA", "2026-08-31", 10000, 0, 1575000}, {"MA", "2026-09-01", 10000, 90000, 1485000},
	} {
		p := statePlan(t)
		s := p.HouseholdBenefits.StateTax
		if tc.date == "" {
			s.Move = nil
		} else {
			s.Move.Date = tc.date
		}
		s.OpeningState = planning.WorkplaceResidenceState(tc.state)
		rows, err := planning.Forecast(ctx, p, 12)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"plan": p, "months": 12})
		if err != nil {
			t.Fatal(err)
		}
		var public []planning.MonthBalance
		if err = json.Unmarshal(operationResult(t, cli, string(raw), "ops", "forecast"), &public); err != nil || len(public) != 13 {
			t.Fatal(len(public), err)
		}
		for i := range rows {
			if !rows[i].Equal(public[i]) {
				t.Fatalf("Go/CLI mismatch %s %s month %d", tc.state, tc.date, i)
			}
		}
		for _, v := range []struct {
			month           int
			tax, fed, gross int64
			day             string
		}{{6, tc.tax6, 44000, 200000, "2026-06-30"}, {8, tc.tax8, 396000, 1800000, "2026-08-31"}} {
			f := rows[v.month].WorkplaceStateTax
			if f == nil || len(f.Payments) != 1 || len(f.States) != 2 {
				t.Fatal(f)
			}
			pay := f.Payments[0]
			if f.PolicyYear != 2026 || pay.AccountID != "previous-employer" || pay.Date != v.day || pay.Distribution.Cents() != v.gross || pay.Tax.Cents() != v.tax || rows[v.month].Benefits.Accounts[0].Tax.Cents() != v.fed {
				t.Fatal(v, pay)
			}
			if pay.State == "FL" && pay.Taxable.Cents() != 0 || pay.State == "MA" && pay.Taxable.Cents() != v.gross {
				t.Fatal(pay)
			}
		}
		if rows[12].Cash.Cents() != tc.cash || rows[12].NetWorth.Cents() != 3000000+tc.cash {
			t.Fatal(rows[12])
		}
	}
	p := statePlan(t)
	raw, _ := json.Marshal(p)
	var annual struct {
		Data struct {
			Summary []struct {
				WorkplaceStateTax struct {
					States []struct {
						State                             string
						Distributions, Taxable, Liability float64
					}
					Payments []struct{ Date string }
				}
			}
		}
	}
	if err := json.Unmarshal(operationResult(t, cli, string(raw), "invest", "forecast", "-"), &annual); err != nil {
		t.Fatal(err)
	}
	a := annual.Data.Summary[1].WorkplaceStateTax
	if len(a.States) != 2 || a.States[0].Distributions != 2000 || a.States[0].Liability != 100 || a.States[1].Distributions != 18000 || a.States[1].Taxable != 0 || len(a.Payments) != 2 {
		t.Fatal(a)
	}
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err = h.CreateScenario(ctx, "move", p); err != nil {
		t.Fatal(err)
	}
	receipt, err := h.ForecastWithReceipt(ctx, "move", 12)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := planning.ReplayForecast(ctx, receipt)
	if err != nil {
		t.Fatal(err)
	}
	if len(replayed) != 13 || !receipt.Rows[8].Equal(replayed[8]) || replayed[8].WorkplaceStateTax.Payments[0].State != "FL" {
		t.Fatal("state allocation missing from receipt")
	}
}

func TestWorkplaceStateScope(t *testing.T) {
	for _, q := range []struct {
		field  string
		modify func(*planning.Plan)
	}{
		{"openingState", func(p *planning.Plan) { p.HouseholdBenefits.StateTax.OpeningState = "CA" }},
		{"date", func(p *planning.Plan) { p.HouseholdBenefits.StateTax.Move.Date = "2026-02-30" }},
		{"privatePretax401kIds", func(p *planning.Plan) { p.HouseholdBenefits.StateTax.PrivatePretax401KIds = []string{"no-such-plan"} }},
		{"2026", func(p *planning.Plan) { p.HouseholdBenefits.FirstCalendarYear = 2027 }},
	} {
		p := statePlan(t)
		q.modify(&p)
		_, err := planning.Forecast(t.Context(), p, 1)
		if err == nil || !strings.Contains(err.Error(), q.field) {
			t.Fatalf("%s: %v", q.field, err)
		}
	}
	p := statePlan(t)
	if _, err := planning.Forecast(t.Context(), p, 13); err == nil || !strings.Contains(err.Error(), "2026") {
		t.Fatal(err)
	}
}
