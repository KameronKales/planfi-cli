package invest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	samples "github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/planwire"
)

func publicObservation(t *testing.T, public []byte) *cashObservation {
	t.Helper()
	raw, err := planwire.ToEngine(public)
	if err != nil {
		t.Fatal(err)
	}
	return EffectiveBudgetCash(raw)
}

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
	for _, args := range [][]string{{"start"}, {"edit", "-as", "fork", "stocks.monthlyContribution.amount", `"300.00"`}} {
		if s := run(nil, args...); !strings.Contains(s, "reconciled Budget cash of $150.00 as of 2024-01-31") {
			t.Fatal(s)
		}
	}
	file := filepath.Join(dir, "fork.json")
	run(nil, "edit", "-out", file, "stocks.monthlyContribution.amount", `"300.00"`)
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
		o := publicObservation(t, plan.Data.Input)
		if o == nil || o.Cents != c.want || o.AsOf != c.date || o.Selector != "latest" || o.Kind != "reconciled" {
			t.Fatalf("inconsistent cash evidence: %s %+v", c.ref, o)
		}
	}
	if s := run(nil, "use-budget-cash", "-plan", "fork", "-status"); !strings.Contains(s, "snapshot") {
		t.Fatal(s)
	}
	run(nil, "edit", "-plan", "fork", "cash.initialValue.amount", `"17.00"`)
	if o := publicObservation(t, []byte(run(nil, "extract", "@fork"))); o != nil {
		t.Fatal("manual edit retained Budget evidence")
	}
	if s := run(nil, "edit", "cash.initialValue", `{"currency":"USD","amount":"125.00"}`); !strings.Contains(s, "independent assumption") {
		t.Fatal(s)
	}
	run(nil, "use-budget-cash", "-unlink")
	s := run(nil, "extract", "@default")
	var d struct {
		Cash struct {
			InitialValue struct{ Currency, Amount string }
		}
	}
	if err := json.Unmarshal([]byte(s), &d); err != nil || d.Cash.InitialValue.Currency != "USD" || d.Cash.InitialValue.Amount != "125.00" || publicObservation(t, []byte(s)) != nil {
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

func TestCanonicalRequestEditAndSavedReview(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "household.sqlite")
	t.Setenv("PLANFI_DB", db)
	file := filepath.Join(dir, "request.json")
	if err := os.WriteFile(file, []byte(samples.ForecastRequest()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{"edit", "-file", file, "stocks.initialValue.amount", `"25000.07"`}, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{"edit", "-file", file, "stocks.initialValue", "25000.08"}, nil, io.Discard); err == nil {
		t.Fatal("bare dollars accepted")
	}
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("rejected edit changed source", err)
	}
	var out bytes.Buffer
	if err := Run([]string{"forecast", file}, nil, &out); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Data struct {
			Monthly bool
			Months  int
			Input   json.RawMessage
			Summary []struct {
				Numeric struct {
					Total float64 `json:"totalNetWorth"`
				} `json:"_num"`
			}
		}
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Data.Monthly || result.Data.Months != 12 || len(result.Data.Summary) != 13 || result.Data.Summary[0].Numeric.Total != 30000.07 {
		t.Fatal("wrapper's months or plan value lost")
	}
	checkPlan := func(raw []byte) {
		t.Helper()
		var plan struct {
			Stocks struct {
				InitialValue struct{ Currency, Amount string }
			}
		}
		if err := json.Unmarshal(raw, &plan); err != nil || plan.Stocks.InitialValue.Currency != "USD" || plan.Stocks.InitialValue.Amount != "25000.07" {
			t.Fatalf("want typed 25000.07 in stocks.initialValue: %s (%v)", raw, err)
		}
	}
	checkPlan(result.Data.Input)
	if err := DataContext(t.Context(), []string{"migrate", file}, io.Discard, nil); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Run([]string{"extract", "@default"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	checkPlan(out.Bytes())
	var captured []byte
	for _, args := range [][]string{{"-as-of", "2024-01-31", "-save"}, {"-show", "2024-01-31"}, {"-replay", "2024-01-31"}} {
		out.Reset()
		if err := Review(t.Context(), append(args, "-format", "json"), &out, "test"); err != nil {
			t.Fatal(err)
		}
		var review struct{ EffectivePlan, AssumptionsWithDefaults json.RawMessage }
		if err := json.Unmarshal(out.Bytes(), &review); err != nil {
			t.Fatal(err)
		}
		checkPlan(review.EffectivePlan)
		checkPlan(review.AssumptionsWithDefaults)
		if captured == nil {
			captured = bytes.Clone(out.Bytes())
		} else if !bytes.Equal(captured, out.Bytes()) {
			t.Fatal("saved and replayed review differ")
		}
	}
}

func TestMigrationRejectsMalformedCanonicalInputs(t *testing.T) {
	db := filepath.Join(t.TempDir(), "household.sqlite")
	t.Setenv("PLANFI_DB", db)
	for _, plan := range []string{
		strings.Replace(samples.Plan, `"25000.00"`, `"25000.001"`, 1),
		strings.Replace(samples.Plan, `"lifeExpectancy": 90`, `"lifeExpectancy": 90, "misspelled": 1`, 1),
		strings.Replace(samples.Plan, `"years": 30`, `"years": 30, "data":{"models":[]}`, 1),
	} {
		if err := DataMode(t.Context(), []string{"migrate", "-"}, strings.NewReader(plan), io.Discard, nil, cli.Batch); err == nil {
			t.Fatal("invalid canonical plan imported")
		}
	}
	if err := Run([]string{"extract", "@default"}, nil, io.Discard); err == nil {
		t.Fatal("invalid migration created a scenario")
	}
}

func TestOptionalCashCreatedOnlyWhenUsed(t *testing.T) {
	db := filepath.Join(t.TempDir(), "household.sqlite")
	t.Setenv("PLANFI_DB", db)
	var plan map[string]json.RawMessage
	if err := json.Unmarshal([]byte(samples.Plan), &plan); err != nil {
		t.Fatal(err)
	}
	delete(plan, "cash")
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := DataMode(t.Context(), []string{"migrate", "-"}, bytes.NewReader(raw), io.Discard, nil, cli.Batch); err != nil {
		t.Fatal(err)
	}
	call := func(args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		if err := Run(args, nil, &out); err != nil {
			t.Fatal(args, err)
		}
		return out.Bytes()
	}
	absent := func() {
		t.Helper()
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(call("extract", "@"), &fields); err != nil {
			t.Fatal(err)
		}
		if _, ok := fields["cash"]; ok {
			t.Fatal("independent plan acquired a cash account")
		}
	}
	call("accounts", "-statement", "25000", "-as-of", "2024-01-01")
	absent()
	if err := budget.Run(t.Context(), []string{"set-starting-cash", "-"}, strings.NewReader(`{"cash_cents":140007,"as_of":"2024-01-01"}`), io.Discard); err != nil {
		t.Fatal(err)
	}
	call("use-budget-cash", "-link", "-month", "2024-01")
	obs := publicObservation(t, call("extract", "@"))
	if obs == nil || obs.Cents != 140007 {
		t.Fatal("missing linked cash", obs)
	}
	var forecast struct {
		Data struct {
			Summary []struct {
				Numeric struct {
					Cash float64 `json:"cashValue"`
				} `json:"_num"`
			}
		}
	}
	if err := json.Unmarshal(call("forecast", "-monthly", "-months", "1", "@"), &forecast); err != nil || len(forecast.Data.Summary) != 2 || forecast.Data.Summary[0].Numeric.Cash != 1400.07 {
		t.Fatal("linked opening cash mismatch", err)
	}
	call("use-budget-cash", "-unlink")
	absent()
	var out bytes.Buffer
	if err := Review(t.Context(), []string{"-cash", "123.45", "-as-of", "2024-01-31", "-format", "json"}, &out, "test"); err != nil {
		t.Fatal(err)
	}
	absent()
	if err := Review(t.Context(), []string{"-cash", "123.45", "-as-of", "2024-01-31", "-save", "-format", "json"}, io.Discard, "test"); err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Cash struct {
			InitialValue           struct{ Amount string }
			MonthlyContribution    struct{ Amount string }
			AnnualAppreciationRate float64
		}
	}
	if err := json.Unmarshal(call("extract", "@"), &saved); err != nil || saved.Cash.InitialValue.Amount != "123.45" || saved.Cash.MonthlyContribution.Amount != "0.00" || saved.Cash.AnnualAppreciationRate != 0 {
		t.Fatal(saved, err)
	}
}

func TestNativeForecastUsesSchemaYearNumbers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PLANFI_DB", filepath.Join(dir, "household.sqlite"))
	file := filepath.Join(dir, "plan.json")
	for _, c := range []struct {
		years  string
		months int
	}{{"1.0", 12}, {"1e1", 120}, {"1.5", 18}} {
		plan := strings.Replace(samples.Plan, `"years": 30`, `"years": `+c.years, 1)
		if err := os.WriteFile(file, []byte(plan), 0600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"compare", file, file}, {"start", "-file", file}} {
			if err := Run(args, nil, io.Discard); err != nil {
				t.Fatal(args, err)
			}
		}
		for _, tc := range []struct {
			args   []string
			months int
		}{{[]string{"forecast", "-monthly", file}, c.months}, {[]string{"forecast", "-monthly", "-months", "2", file}, 2}} {
			var out bytes.Buffer
			if err := Run(tc.args, nil, &out); err != nil {
				t.Fatal(tc.args, err)
			}
			var report struct {
				Data struct{ Summary []json.RawMessage }
			}
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || len(report.Data.Summary) != 1+tc.months {
				t.Fatal(c.years, tc.months, len(report.Data.Summary), err)
			}
		}
	}
}

func TestLegacyMigrationArchivesOriginalAndRejectsSubcentAtomically(t *testing.T) {
	doc, err := planwire.ToEngine([]byte(samples.Plan))
	if err != nil {
		t.Fatal(err)
	}
	legacy := `{"historicalOnly":{"counter":9007199254740993},` + string(doc[1:]) + "\n"
	for _, tc := range []struct{ name, contents, id string }{
		{"plain", legacy, "default"},
		{"browser", `{"data":{"models":[{"id":"profile","input":` + legacy + `}]}}` + "\n", "profile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PLANFI_DB", filepath.Join(t.TempDir(), "household.sqlite"))
			run := func(input string, args ...string) (string, error) {
				var out bytes.Buffer
				err := DataMode(t.Context(), args, strings.NewReader(input), &out, nil, cli.Batch)
				return out.String(), err
			}
			bad := strings.Replace(tc.contents, `"initialValue":25000.00`, `"initialValue":25000.001`, 1)
			if bad == tc.contents {
				t.Fatal("fixture did not change")
			}
			if _, err := run(bad, "migrate", "-"); err == nil {
				t.Fatal("subcent account was imported")
			}
			if _, err := run("", "original", fmt.Sprintf("%x", sha256.Sum256([]byte(bad)))); err == nil {
				t.Fatal("failed import retained an original")
			}
			if _, err := run(tc.contents, "migrate", "-"); err != nil {
				t.Fatal(err)
			}
			if _, err := run(tc.contents, "migrate", "-"); err != nil {
				t.Fatal("retry", err)
			}
			original, err := run("", "original", fmt.Sprintf("%x", sha256.Sum256([]byte(tc.contents))))
			if err != nil || original != tc.contents {
				t.Fatal("original changed", err)
			}
			var extracted bytes.Buffer
			if err := Run([]string{"extract", "@" + tc.id}, nil, &extracted); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(extracted.String(), "historicalOnly") {
				t.Fatal("extension exposed as supported assumption")
			}
			if _, err := planwire.ToEngine(extracted.Bytes()); err != nil {
				t.Fatal(err)
			}
		})
	}
}
