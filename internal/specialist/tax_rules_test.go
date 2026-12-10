package specialist

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Golden values were checked independently of the registry in the original
// tax-figure conformance suite. They must never be generated from the rule data.
func TestReviewedTaxRules(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/tax-conformance.json")
	if err != nil {
		t.Fatal(err)
	}
	var pins struct {
		Figures  [][]any      `json:"GOLDEN"`
		Ages     [][2]float64 `json:"RMD_GOLDEN"`
		Brackets [][]any      `json:"BRACKET_GOLDEN"`
	}
	if err = json.Unmarshal(raw, &pins); err != nil {
		t.Fatal(err)
	}
	var rules taxRules
	if err = json.Unmarshal(taxRuleData, &rules); err != nil {
		t.Fatal(err)
	}
	ctx := newEvaluation(environment{})
	pinned := map[string]bool{}
	key := func(parts ...any) string {
		values := make([]string, len(parts))
		for i, v := range parts {
			values[i] = fmt.Sprint(v)
		}
		return strings.Join(values, "|")
	}
	check := func(label string, fig value, want float64) {
		t.Helper()
		if nullish(fig) || get(fig, "value") != want {
			t.Fatalf("%s: expected %v, got %v", label, want, plain(fig))
		}
		cite := text(get(fig, "citation"))
		if !strings.Contains(rules.Sources[cite], "https://") {
			t.Fatalf("%s: missing source locator for %s", label, cite)
		}
		switch get(fig, "status") {
		case "enacted", "scheduled", "sunset", "projected":
		default:
			t.Fatalf("%s: missing temporal status", label)
		}
		pinned[label] = true
	}
	for _, p := range pins.Figures {
		qualifier := p[2]
		if qualifier == nil {
			qualifier = undefined
		}
		check(key(p[0], p[1], p[2]), ctx.tax_figures_getTaxFigure(p[0], p[1], qualifier), p[3].(float64))
	}
	for _, p := range pins.Ages {
		for _, year := range rules.UniformLifetime.Years {
			age := strconv.Itoa(int(p[0]))
			check(key("rmd_uniform_lifetime", year, age), ctx.tax_figures_getTaxFigure("rmd_uniform_lifetime", float64(year), age), p[1])
		}
	}
	for _, p := range pins.Brackets {
		table := get(get(get(tax_figures_TAX_FIGURES, p[0]), p[1]), p[2])
		row := value(undefined)
		for _, v := range elements(table) {
			if number(get(v, "low")) <= p[3].(float64) && p[3].(float64) < number(get(v, "high")) {
				row = v
				break
			}
		}
		if nullish(row) {
			t.Fatalf("missing bracket for %v", p)
		}
		check(key(p[0], p[1], p[2], get(row, "low")), row, p[4].(float64))
	}
	for _, param := range keys(tax_figures_TAX_FIGURES) {
		years := get(tax_figures_TAX_FIGURES, param)
		for _, year := range keys(years) {
			entry := get(years, year)
			if !isUndefined(get(entry, "value")) {
				if !pinned[key(param, year, nil)] {
					t.Fatalf("missing independent pin for %s %s", param, year)
				}
				continue
			}
			for _, qual := range keys(entry) {
				v := get(entry, qual)
				if rows, ok := v.(*array); ok {
					low := float64(0)
					for _, r := range rows.items {
						if get(r, "low") != low || !pinned[key(param, year, qual, low)] {
							t.Fatalf("missing or unpinned bracket %s %s %s %v", param, year, qual, low)
						}
						low = number(get(r, "high"))
					}
					if !math.IsInf(low, 1) {
						t.Fatalf("missing open-ended bracket: %s %s", param, year)
					}
				} else if !pinned[key(param, year, qual)] {
					t.Fatalf("missing independent pin for %s %s %s", param, year, qual)
				}
			}
		}
	}
}

func TestFederalOrdinaryBracketBoundary(t *testing.T) {
	ctx := newEvaluation(environment{})
	rows := elements(get(federal_tax_BRACKETS_2026, "single"))
	if len(rows) != 7 || get(rows[0], "upTo") != 12400.0 || get(rows[1], "rate") != 0.12 || !math.IsInf(number(get(rows[6], "upTo")), 1) {
		t.Fatal("2026 ordinary bracket boundary changed")
	}
	// The first $12,400 of single taxable income incurs $1,240 tax. The next
	// $100 incurs $12. Check the real tax routine across the bracket edge.
	if tax := ctx.federal_tax_federalTax(12500.0, "single"); tax != 1252.0 {
		t.Fatalf("unexpected federal tax: %v", tax)
	}
}

func TestEducation529StatutoryCapsAndGiftExclusion(t *testing.T) {
	if got := Education529K12AnnualCapCents(2025); got != 1000000 {
		t.Fatalf("2025 K-12 cap: got %d, want 1000000", got)
	}
	if got := Education529K12AnnualCapCents(2026); got != 2000000 {
		t.Fatalf("2026 K-12 cap: got %d, want 2000000", got)
	}
	if Education529StudentLoanLifetimeCapCents != 1000000 {
		t.Fatalf("student loan lifetime cap: got %d, want 1000000", Education529StudentLoanLifetimeCapCents)
	}
	excl, ok := AnnualGiftExclusionCents(2026)
	if !ok || excl != 1900000 {
		t.Fatalf("2026 annual gift exclusion: got (%d, %v), want (1900000, true)", excl, ok)
	}
	if excl, ok := AnnualGiftExclusionCents(2027); ok || excl != 0 {
		t.Fatalf("2027 annual gift exclusion should be unsupported, got (%d, %v)", excl, ok)
	}
}
