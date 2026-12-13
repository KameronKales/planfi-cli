package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRentalImportFeedsCalculator(t *testing.T) {
	c := isolatedCLI(t)
	base := c.must("", "invest", "example", "str-calculator")
	calc := func(location string) (float64, map[string]any) {
		t.Helper()
		out := c.must(base, "invest", "calculate", "-rental-location", location, "str-calculator", "-")
		var v struct {
			MarketInputs struct {
				DataProvenance map[string]any `json:"dataProvenance"`
			} `json:"marketInputs"`
			Metrics struct {
				Gross float64 `json:"grossAnnualRevenue"`
			} `json:"metrics"`
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatal(err)
		}
		return v.Metrics.Gross, v.MarketInputs.DataProvenance
	}
	_, bundled := calc("Sample Harbor, NC")
	if bundled["origin"] != "bundled-dataset" || bundled["source"] != "PlanFi synthetic example" {
		t.Fatal(bundled)
	}
	rows := `{"schemaVersion":1,"markets":[{"city":"Sample Harbor","state":"NC","aliases":["Sample Port"],"adr":120,"occupancy":0.5,"source":"Example survey","asOf":"2026-11"},{"city":"Sample Harbor","state":"CA","aliases":["Sample Port"],"adr":100,"occupancy":0.4,"source":"Example observation","asOf":"2026-11"}]}`
	path := c.write("markets.json", rows)
	c.must("", "data", "rentals", "-file", path)
	for _, location := range []string{"Sample Harbor, North Carolina", "Sample Port, NC"} {
		gross, p := calc(location)
		if gross != 21900 || p["origin"] != "imported-dataset" || p["asOf"] != "2026-11" || p["source"] != "Example survey" {
			t.Fatal(location, gross, p)
		}
	}
	for _, location := range []string{"Sample Harbor", "Sample Port", "Neverland, NC"} {
		if _, err := c.call(base, "invest", "calculate", "-rental-location", location, "str-calculator", "-"); err == nil {
			t.Errorf("accepted ambiguous or unknown %s", location)
		}
	}
	c.write("markets.json", strings.Replace(rows, `"adr":120`, `"adr":-1`, 1))
	if _, err := c.call("", "data", "rentals", "-file", path); err == nil {
		t.Fatal("invalid replacement accepted")
	}
	if gross, _ := calc("Sample Harbor NC"); gross != 21900 {
		t.Fatal("failed import replaced cache")
	}
	c.must("", "data", "rentals", "-reset")
	if _, p := calc("Sample Harbor NC"); p["origin"] != "bundled-dataset" {
		t.Fatal(p)
	}
}

func TestTaxSourcesAvailableWithoutHousehold(t *testing.T) {
	c := isolatedCLI(t)
	info := c.must("", "data", "tax")
	var rules struct {
		RulesVersion      string
		SupportedTaxYears []int
	}
	if err := json.Unmarshal([]byte(info), &rules); err != nil || rules.RulesVersion != "2026.7" || len(rules.SupportedTaxYears) != 1 || rules.SupportedTaxYears[0] != 2026 {
		t.Fatal(info, err)
	}
	type figure struct {
		Value                 float64
		SourceLocator, Status string
	}
	for _, tc := range []struct {
		args []string
		want float64
	}{
		{[]string{"standard_deduction", "2026", "single"}, 16100},
		{[]string{"rmd_uniform_lifetime", "2025", "75"}, 24.6},
		{[]string{"savers_credit", "2026", "single", "30000"}, 10},
		{[]string{"charitable_agi_floor_rate", "2026"}, 0.5},
		{[]string{"charitable_agi_floor_rate", "--year", "2026"}, 0.5},
		{[]string{"charitable_non_itemizer_cash_limit", "--year=2026", "mfj"}, 2000},
		{[]string{"additional_aged_standard_deduction", "2026", "hoh"}, 2050},
		{[]string{"additional_aged_standard_deduction", "2026", "mfs"}, 1650},
		{[]string{"senior_deduction_phaseout_start", "2026", "hoh"}, 75000},
		{[]string{"itemized_deduction_cap_numerator", "2026"}, 2},
		{[]string{"itemized_deduction_cap_denominator", "2026"}, 37},
	} {
		var f figure
		raw := c.must("", append([]string{"data", "tax"}, tc.args...)...)
		if err := json.Unmarshal([]byte(raw), &f); err != nil || f.Value != tc.want || f.Status != "enacted" || !strings.Contains(f.SourceLocator, "https://") {
			t.Fatal(raw, err)
		}
	}
	for _, args := range [][]string{
		{"standard_deduction", "2035", "single"},
		{"standard_deduction", "2026", "typo"},
		{"savers_credit", "2026", "single"},
		{"savers_credit", "2026", "single", "nan"},
		{"charitable_agi_floor_rate", "--year"},
		{"charitable_agi_floor_rate", "--year", "notayear"},
		{"charitable_agi_floor_rate", "--year", "2026", "--year", "2026"},
	} {
		if _, err := c.call("", append([]string{"data", "tax"}, args...)...); err == nil {
			t.Fatalf("accepted %s", args)
		}
	}
}
