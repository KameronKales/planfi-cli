package invest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/cli"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

func TestCalculatorExamples(t *testing.T) {
	t.Setenv("PLANFI_DB", filepath.Join(t.TempDir(), "planfi.sqlite"))
	for _, name := range validation.CalculatorNames() {
		t.Run(name, func(t *testing.T) {
			var example, answer bytes.Buffer
			if err := Run([]string{"example", name}, nil, &example); err != nil {
				t.Fatal(err)
			}
			if err := Run([]string{"calculate", name}, &example, &answer); err != nil {
				t.Fatal(err)
			}
			if !json.Valid(answer.Bytes()) {
				t.Fatal("invalid output")
			}
		})
	}
}

func TestGuidedPlanAndScenario(t *testing.T) {
	t.Setenv("PLANFI_DB", filepath.Join(t.TempDir(), "planfi.sqlite"))
	dir := t.TempDir()
	base := filepath.Join(dir, "base.json")
	scenario := filepath.Join(dir, "scenario.json")
	if err := Run([]string{"start", "-file", base}, strings.NewReader("40\n65\n90\n25000\n5000\n300\n36000\n5\n2\n"), io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{"edit", "-file", base, "-out", scenario, "stocks.initialValue.amount", `"30000.00"`}, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{"edit", "-file", base, "-out", scenario, "age", "42"}, nil, io.Discard); err == nil {
		t.Fatal("overwrote scenario")
	}
	var out bytes.Buffer
	if err := Run([]string{"compare", base, scenario}, nil, &out); err != nil {
		t.Fatal(err)
	}
	var rows []comparison
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 51 || rows[0].Difference != 5000 {
		t.Fatal("scenario delta", err)
	}
	raw, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = planwire.ToEngine(raw)
	if err != nil {
		t.Fatal(err)
	}
	backup := `{"data":{"models":[{"id":"sample","name":"Example","input":` + string(raw) + `}]}}`
	if err = Run([]string{"extract", "-plan", "sample"}, strings.NewReader(backup), io.Discard); err != nil {
		t.Fatal(err)
	}
	if err = Run([]string{"edit", "-file", base, "stocks.typo", "5"}, nil, io.Discard); err == nil {
		t.Fatal("unrecognized field accepted")
	}
	if err = Run([]string{"edit", "-file", base, "cash.initialValue", `{"currency":"USD","amount":"42.00"}`}, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err = Run([]string{"start", "-file", base}, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
}
func TestBundledBacktest(t *testing.T) {
	t.Setenv("PLANFI_DB", filepath.Join(t.TempDir(), "planfi.sqlite"))
	var out bytes.Buffer
	err := Run([]string{"backtest"}, strings.NewReader(`{"retirementBalance":500000,"annualSpending":20000,"currentAge":65,"lifeExpectancy":90}`), &out)
	var result struct{ TotalScenarios int }
	if err != nil || json.Unmarshal(out.Bytes(), &result) != nil || result.TotalScenarios != 1570 {
		t.Fatal("historical windows", result, err)
	}
}

func TestBacktestRequiredSpending(t *testing.T) {
	t.Setenv("PLANFI_DB", filepath.Join(t.TempDir(), "planfi.sqlite"))
	for _, property := range []string{"", `,"annualSpending":null`} {
		raw := `{"retirementBalance":100000,"currentAge":65,"lifeExpectancy":66` + property + `}`
		err := Run([]string{"backtest"}, strings.NewReader(raw), io.Discard)
		if err == nil || !strings.Contains(err.Error(), "annualSpending") {
			t.Fatal(raw, err)
		}
	}
	var out bytes.Buffer
	raw := `{"retirementBalance":100000,"annualSpending":0,"currentAge":65,"lifeExpectancy":66,"options":{"cashFraction":1,"scenarioCount":1}}`
	if err := Run([]string{"backtest"}, strings.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	var r struct{ SuccessfulScenarios int }
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.SuccessfulScenarios != 1 {
		t.Fatal(out.String(), err)
	}
}

func TestAllProjectionEntryPointsRequireMarketInputs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PLANFI_DB", filepath.Join(dir, "only.sqlite"))
	var plan map[string]any
	doc, err := os.ReadFile("../../examples/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(doc, &plan); err != nil {
		t.Fatal(err)
	}
	plan["age"], plan["retirementAge"], plan["years"], plan["lifeExpectancy"], plan["desiredAnnualSpend"] = 65, 65, 1, 66, map[string]string{"currency": "USD", "amount": "1000.00"}
	stocks := plan["stocks"].(map[string]any)
	stocks["initialValue"] = map[string]string{"currency": "USD", "amount": "100000.00"}
	stocks["individualHoldings"] = []any{map[string]any{"ticker": "HELD", "shares": 2}}
	filename := filepath.Join(dir, "history.json")
	writeMarket := func(prices map[string]float64, bonds bool) {
		t.Helper()
		series := map[string]any{"monthlyReturns": make([]float64, 24), "yearlyDates": []string{"2000-01", "2001-01"}, "prices": prices}
		if bonds {
			series["bondMonthlyReturns"] = make([]float64, 24)
		}
		raw, _ := json.Marshal(series)
		if err := os.WriteFile(filename, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name  string
		args  []string
		input any
	}{
		{"forecast", []string{"forecast", "-market", filename}, plan},
		{"comprehensive", []string{"calculate", "-market", filename, "comprehensive-plan"}, map[string]any{"model": plan}},
		{"solver", []string{"calculate", "-market", filename, "goal-solver"}, map[string]any{"input": plan, "targetFireAge": 65}},
		{"stress routine", []string{"routine", "-market", filename, "survivor-stress-test.runSurvivorStressTest"}, []any{plan, map[string]any{"scenario": "death", "earnerIndex": 0}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			call := func() error {
				raw, err := json.Marshal(c.input)
				if err != nil {
					t.Fatal(err)
				}
				return Run(c.args, bytes.NewReader(raw), io.Discard)
			}
			delete(plan, "portfolioStrategy")
			writeMarket(nil, false)
			if err := call(); err == nil || !strings.Contains(err.Error(), "HELD") {
				t.Fatalf("absence of all prices got %v", err)
			}
			writeMarket(map[string]float64{"OTHER": 23}, false)
			if err := call(); err == nil || !strings.Contains(err.Error(), "HELD") {
				t.Fatalf("absent ticker got %v", err)
			}
			writeMarket(map[string]float64{"HELD": 25}, false)
			if err := call(); err != nil {
				t.Fatalf("equity-only inputs: %v", err)
			}
			plan["portfolioStrategy"] = map[string]any{"useTargetAllocation": true, "targetEquityAllocation": .4}
			if err := call(); err == nil || !strings.Contains(err.Error(), "bondMonthlyReturns") {
				t.Fatalf("required bond history got %v", err)
			}
			writeMarket(map[string]float64{"HELD": 25}, true)
			if err := call(); err != nil {
				t.Fatalf("complete inputs: %v", err)
			}
		})
	}
}

func TestGuidedAnnualStockLoss(t *testing.T) {
	t.Setenv("PLANFI_DB", filepath.Join(t.TempDir(), "synthetic.sqlite"))
	file := filepath.Join(t.TempDir(), "loss.json")
	answers := "50\n51\n51\n25000\n5000\n0\n1200\n-101\n-20\n0\n"
	var output bytes.Buffer
	if err := Run([]string{"start", "-file", file}, strings.NewReader(answers), &output); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var plan struct {
		Stocks struct {
			Rate float64 `json:"annualAppreciationRate"`
		}
	}
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Stocks.Rate != -.20 || !strings.Contains(output.String(), "Enter a number from -100 to 100") {
		t.Fatal(plan, output.String())
	}
}

func TestReadBackupPassphraseNilStdinAndEdgeCases(t *testing.T) {
	if _, err := cli.ReadBackupPassphrase(cli.PassphraseOptions{UseStdin: true}, nil); !errors.Is(err, cli.ErrInput) {
		t.Fatalf("nil stdin err = %v, want cli.ErrInput", err)
	}
	exactMax := strings.Repeat("a", storage.MaxPassphraseBytes)
	pass, err := cli.ReadBackupPassphrase(cli.PassphraseOptions{UseStdin: true}, strings.NewReader(exactMax+"\r\nsecond-line\n"))
	if err != nil {
		t.Fatalf("exact max passphrase failed: %v", err)
	}
	if string(pass) != exactMax {
		t.Fatalf("got len=%d, want %d", len(pass), storage.MaxPassphraseBytes)
	}
	clear(pass)

	if _, err := cli.ReadBackupPassphrase(cli.PassphraseOptions{UseStdin: true}, strings.NewReader(exactMax+"b\n")); err == nil {
		t.Fatal("accepted 4097-byte passphrase from stdin")
	}
}
