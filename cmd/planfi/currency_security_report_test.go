package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestCurrencySecurityReportCLI(t *testing.T) {
	c := isolatedCLI(t)
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", "examples", "security-currency", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, step := range []struct{ op, name string }{{"set-reporting-currency", "pounds"}, {"save-investment-account", "opening"}, {"save-investment-account", "closing"}} {
		if out, err := c.call(read(step.name), "--json", "ops", step.op); err != nil {
			t.Fatal(out, err)
		}
	}
	input := read("report")
	out, err := c.call(input, "ops", "currency-security-report", "--html")
	if err != nil || !strings.Contains(out, "missing USD to GBP exchange rate on or before 2024-12-31") || strings.Contains(out, `id="positions"`) {
		t.Fatal(err, out)
	}
	if out, err = c.call(read("rates"), "--json", "ops", "save-exchange-rates"); err != nil {
		t.Fatal(err, out)
	}
	out, err = c.call(input, "--json", "ops", "currency-security-report")
	var result struct {
		OK     bool
		Result planning.CurrencySecurityReportResult
	}
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || !result.OK || result.Result.Rows[0].Gain.Amount != "-3.00" || result.Result.HouseholdGain.Value.Currency != "GBP" {
		t.Fatal(err, out)
	}
	out, err = c.call(input, "ops", "currency-security-report", "--html")
	if err != nil || !strings.Contains(out, `data-currency="GBP" data-precision="2"`) || !strings.Contains(out, "-3.00 GBP") || !strings.Contains(out, "-3.7500%") || strings.Contains(out, "<script src=") {
		t.Fatal(err, out)
	}
}
