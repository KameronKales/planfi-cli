package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestSharedEnvelopeAssignments(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "budget.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			usd := planning.USDFromCents
			q := planning.EnvelopePrioritiesRequest{Date: "2026-04-02", Targets: []planning.EnvelopeGoal{
				{Category: "roof", Target: usd(1), DueDate: "2026-04-03"},
				{Category: "travel", Target: usd(10000), DueDate: "2026-04-03"},
			}}
			if _, err = h.QuoteEnvelopePriorities(ctx, q); err == nil {
				t.Fatal("missing opening cash accepted")
			}
			if _, err = h.SetOpeningCash(ctx, "2026-04-01", usd(10000), ""); err != nil {
				t.Fatal(err)
			}
			if _, err = h.SaveEntry(ctx, planning.Entry{ID: "repair", Name: "Repair", Kind: planning.Expense, Category: "roof", Amount: usd(2200), Frequency: planning.Once, StartDate: q.Date}, ""); err != nil {
				t.Fatal(err)
			}
			move := func(id, date, category string, amount planning.USD) {
				t.Helper()
				if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: id, Date: date, To: category, Amount: amount}); err != nil {
					t.Fatal(err)
				}
			}
			// $78 cash after the repair, -$22 in roof, plus $5 already promised for May.
			// Covering the $22 deficit reclassifies the prior repair; it does not spend it again.
			move("may-bill", "2026-05-01", "school", usd(500))
			report := func() planning.EnvelopeReport {
				t.Helper()
				r, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: q.Date})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			before := report()
			r, err := h.QuoteEnvelopePriorities(ctx, q)
			if err != nil || r.TotalRequired != usd(12201) || r.TotalProposed != usd(9500) || r.TotalShortfall != usd(2701) || r.Items[0].Funded != usd(-2200) || r.Items[0].Proposed != usd(2201) || r.Items[1].Proposed != usd(7299) {
				t.Fatal(r, err)
			}
			if after := report(); !reflect.DeepEqual(before, after) {
				t.Fatal(before, after)
			}
			for _, item := range r.Items {
				move("accept-"+item.Category, q.Date, item.Category, item.Proposed)
			}
			future, err := h.CategoryEnvelopes(ctx, planning.EnvelopeRequest{Date: "2026-05-01"})
			if err != nil || future.Unassigned != usd(0) || future.Cash != usd(7800) {
				t.Fatal(future, err)
			}
		})
	}
}

func TestEnvelopePriorityValidation(t *testing.T) {
	c := isolatedCLI(t)
	c.must(`{"date":"2026-04-01","amount":{"currency":"USD","amount":"0.00"}}`, "--json", "ops", "set-opening-cash")
	goal := `{"category":"roof","dueDate":"2026-04-02","target":{"currency":"USD","amount":"10.01"}}`
	for _, tc := range []struct{ goals, pointer string }{
		{"[]", "/targets"},
		{"[" + goal + "," + goal + "]", "/targets/1/category"},
		{"[" + strings.Replace(goal, "roof", "Roof", 1) + "]", "/targets/0/category"},
		{"[" + strings.Replace(goal, "2026-04-02", "2026-02-30", 1) + "]", "/targets/0/dueDate"},
		{"[" + strings.Replace(goal, "10.01", "-10.01", 1) + "]", "/targets/0/target"},
		{`[{"category":"roof","dueDate":"2026-04-02"}]`, "/targets/0/target"},
	} {
		out, err := c.call(`{"date":"2026-04-01","targets":`+tc.goals+"}", "--json", "ops", "quote-envelope-priorities")
		if err == nil || !strings.Contains(out, `"pointer":"`+tc.pointer+`"`) {
			t.Fatal(tc, out, err)
		}
	}
	var got planning.EnvelopePrioritiesResult
	raw := operationResult(t, c, `{"date":"2026-04-01","targets":[`+goal+`]}`, "ops", "quote-envelope-priorities")
	if err := json.Unmarshal(raw, &got); err != nil || got.TotalProposed.Cents() != 0 || got.TotalShortfall.Cents() != 1001 {
		t.Fatal(got, err)
	}
}
