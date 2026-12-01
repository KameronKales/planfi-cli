package invest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/budget"
)

func TestLinkedForksFreezeEffectiveCash(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PLANFI_DB", filepath.Join(dir, "finance.sqlite"))
	var out bytes.Buffer
	run := func(input io.Reader, args ...string) string {
		t.Helper()
		out.Reset()
		if err := Run(args, input, &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}
	budgetRun := func(body string, cmd string) {
		t.Helper()
		if err := budget.Run(context.Background(), []string{cmd, "-"}, strings.NewReader(body), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	run(strings.NewReader("40\n65\n90\n25000\n5000\n300\n36000\n5\n2\n"), "start")
	budgetRun(`{"cash_cents":10000,"as_of":"2024-01-01"}`, "set-starting-cash")
	budgetRun(`{"month":"2024-01","actual_cash_cents":15000}`, "confirm-month-end")
	run(nil, "use-budget-cash", "-month", "latest", "-link")
	for _, args := range [][]string{{"start"}, {"edit", "-as", "fork", "stocks.monthlyContribution", "300"}} {
		if s := run(nil, args...); !strings.Contains(s, "reconciled Budget cash of $150.00 as of 2024-01-31") {
			t.Fatal(s)
		}
	}
	file := filepath.Join(dir, "fork.json")
	run(nil, "edit", "-out", file, "stocks.monthlyContribution", "300")
	for _, ref := range []string{"@fork", file} {
		var rows []comparison
		if err := json.Unmarshal([]byte(run(nil, "compare", "@default", ref)), &rows); err != nil || len(rows) == 0 {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Difference != 0 {
				t.Fatalf("%s: %+v", ref, row)
			}
		}
	}
	budgetRun(`{"month":"2024-02","actual_cash_cents":20000}`, "confirm-month-end")
	for _, c := range []struct {
		ref  string
		want int64
		date string
	}{{"@default", 20000, "2024-02-29"}, {"@fork", 15000, "2024-01-31"}, {file, 15000, "2024-01-31"}} {
		var plan struct {
			Data struct{ Input json.RawMessage }
		}
		if err := json.Unmarshal([]byte(run(nil, "forecast", c.ref)), &plan); err != nil {
			t.Fatal(err)
		}
		o := observationFrom(plan.Data.Input)
		if o == nil || o.Cents != c.want || o.AsOf != c.date || o.Selector != "latest" || o.Kind != "reconciled" {
			t.Fatalf("inconsistent cash evidence: %s %+v", c.ref, o)
		}
	}
	if s := run(nil, "use-budget-cash", "-plan", "fork", "-status"); !strings.Contains(s, "snapshot") {
		t.Fatal(s)
	}
	run(nil, "edit", "-plan", "fork", "cash.initialValue", "17")
	if o := observationFrom([]byte(run(nil, "extract", "@fork"))); o != nil {
		t.Fatal("manual edit retained Budget evidence")
	}
	if s := run(nil, "edit", "cash.initialValue", "125"); !strings.Contains(s, "independent assumption") {
		t.Fatal(s)
	}
	run(nil, "use-budget-cash", "-unlink")
	s := run(nil, "extract", "@default")
	var d struct {
		Cash struct{ InitialValue float64 }
	}
	if err := json.Unmarshal([]byte(s), &d); err != nil || d.Cash.InitialValue != 125 || observationFrom([]byte(s)) != nil {
		t.Fatal("failed to restore edited independent amount")
	}
}

func TestScenarioInputAndFieldHelp(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PLANFI_DB", filepath.Join(dir, "finance.sqlite"))
	example, err := os.ReadFile("../../examples/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := DataContext(context.Background(), []string{"migrate", "../../examples/plan.json"}, io.Discard, nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	run := func(stdin io.Reader, args ...string) string {
		t.Helper()
		out.Reset()
		if err := Run(args, stdin, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if !strings.Contains(run(nil, "plans"), `"id": "default"`) {
		t.Fatal("missing saved scenario")
	}
	if !strings.Contains(run(strings.NewReader(""), "plans", "-saved"), `"id": "default"`) {
		t.Fatal("explicit list failed")
	}
	for _, args := range [][]string{{"forecast"}, {"forecast", "@default"}, {"forecast", "-plan", "default"}, {"extract"}} {
		if !json.Valid([]byte(run(nil, args...))) {
			t.Fatal(args)
		}
	}
	if got := run(bytes.NewReader(example), "forecast"); !json.Valid([]byte(got)) {
		t.Fatal("piped input failed")
	}
	backup := `{"data":{"models":[{"id":"legacy","name":"Old","input":` + string(example) + `}]}}`
	if got := run(strings.NewReader(backup), "plans", "-"); !strings.Contains(got, "legacy") {
		t.Fatal(got)
	}
	if err := Run([]string{"extract", "@missing"}, nil, io.Discard); err == nil || !strings.Contains(err.Error(), `"missing"`) || !strings.Contains(err.Error(), "planfi data list") {
		t.Fatal(err)
	}
	for _, cmd := range []string{"forecast", "quote", "compare", "fields", "use-budget-cash"} {
		h := run(nil, "help", cmd)
		if h != run(nil, cmd, "--help") || !strings.Contains(h, "Usage: planfi invest [-db FILE] "+cmd) {
			t.Fatal(h)
		}
	}
	guide := run(nil, "fields", "-search", "stocks.annualAppreciationRate")
	for _, text := range []string{"stocks.annualAppreciationRate", "annual real fraction", "0.05"} {
		if !strings.Contains(guide, text) {
			t.Fatal(guide)
		}
	}
	if got := run(nil, "fields", "-search", "earners.0.annualSalary"); !strings.Contains(got, "earners.0.annualSalary") {
		t.Fatal(got)
	}
	if got := run(nil, "fields", "emergency-fund"); !strings.Contains(got, "monthlyEssentialExpenses") || len(strings.Split(got, "\n")) > 30 {
		t.Fatal(got)
	}
	if s := run(nil, "fields", "-schema", "emergency-fund"); !json.Valid([]byte(s)) || !strings.Contains(s, "definitions") {
		t.Fatal("schema output")
	}
	if err := Run([]string{"fields", "-search", "thisfielddoesnotexist"}, nil, io.Discard); err == nil {
		t.Fatal("expected no matches")
	}
}

func TestGuideRejectsImpossibleRetirementAge(t *testing.T) {
	t.Setenv("PLANFI_DB", filepath.Join(t.TempDir(), "finance.sqlite"))
	var out bytes.Buffer
	err := Run([]string{"start"}, strings.NewReader("15\n120\n65\n90\n1000\n20\n10\n2000\n3\n2\n"), &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"15 to 115", "after inflation", "today's dollars", "Saved scenario"} {
		if !strings.Contains(out.String(), s) {
			t.Fatal(out.String())
		}
	}
}
