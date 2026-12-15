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
	// Verify married_separate 2026 ordinary brackets (IRS Rev. Proc. 2025-32 §2.01 / IRC §1(j)(2)(D)).
	mfsRows := elements(get(federal_tax_BRACKETS_2026, "married_separate"))
	wantCaps := []float64{12400.0, 50400.0, 105700.0, 201775.0, 256225.0, 384350.0}
	wantRates := []float64{0.1, 0.12, 0.22, 0.24, 0.32, 0.35, 0.37}
	if len(mfsRows) != 7 {
		t.Fatalf("2026 married_separate ordinary brackets len = %d, want 7", len(mfsRows))
	}
	for i, capVal := range wantCaps {
		if get(mfsRows[i], "upTo") != capVal || get(mfsRows[i], "rate") != wantRates[i] {
			t.Fatalf("2026 married_separate bracket %d = (%v, %v), want (%v, %v)",
				i, get(mfsRows[i], "upTo"), get(mfsRows[i], "rate"), capVal, wantRates[i])
		}
	}
	if !math.IsInf(number(get(mfsRows[6], "upTo")), 1) || get(mfsRows[6], "rate") != wantRates[6] {
		t.Fatalf("2026 married_separate top bracket = (%v, %v), want (+Inf, 0.37)",
			get(mfsRows[6], "upTo"), get(mfsRows[6], "rate"))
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

func TestTable4MortalityProbability(t *testing.T) {
	for _, outOfBounds := range []int{-100, -1, 121, 150} {
		if q, ok := Table4MortalityProbability(outOfBounds); ok || q != 0 {
			t.Fatalf("Table4MortalityProbability(%d) = (%v, %v), want (0, false)", outOfBounds, q, ok)
		}
	}
	// Verify every age 0..120 resolves from the embedded 2026 Table 4 registry.
	for age := 0; age <= 120; age++ {
		q, ok := Table4MortalityProbability(age)
		if !ok {
			t.Fatalf("Table4MortalityProbability(%d) returned ok=false, want true", age)
		}
		if q <= 0 || q > 1 {
			t.Fatalf("Table4MortalityProbability(%d) = %v, want in (0, 1]", age, q)
		}
	}
	// Independently pin representative 26 CFR §1.401(a)(9)-9(e) Table 4 values.
	pins := []struct {
		age  int
		want float64
	}{
		{0, 0.001762},
		{58, 0.004181},
		{63, 0.006624},
		{65, 0.007884},
		{73, 0.013598},
		{119, 0.4},
		{120, 0.4},
	}
	for _, p := range pins {
		q, ok := Table4MortalityProbability(p.age)
		if !ok || q != p.want {
			t.Fatalf("Table4MortalityProbability(%d) = (%v, %v), want (%v, true)", p.age, q, ok, p.want)
		}
	}
}

func TestSingleLifeAnnuityFactorTable4Parity(t *testing.T) {
	// Case E: age 65, $2,400/mo ($28,800/yr), 4% discount rate, 2026 Table 4.
	factor := singleLifeAnnuityFactor(65, 2026, 0.04)
	gotCents := int64(math.Round(28800.0 * factor * 100))
	const wantCents int64 = 40094561 // $400,945.61
	if gotCents != wantCents {
		t.Fatalf("singleLifeAnnuityFactor(65, 2026, 0.04) * $28,800 = %d cents, want %d cents", gotCents, wantCents)
	}

	// Recomputing via exported Table4MortalityProbability must match exactly.
	discountedSurvival, viaExport := 1.0, 0.0
	for attained := 65; attained <= 120; attained++ {
		q, ok := Table4MortalityProbability(attained)
		if !ok {
			t.Fatalf("Table4MortalityProbability(%d) unexpectedly missing", attained)
		}
		discountedSurvival *= (1 - q) / 1.04
		viaExport += discountedSurvival
	}
	viaExportCents := int64(math.Round(28800.0 * viaExport * 100))
	if viaExportCents != wantCents {
		t.Fatalf("Table4MortalityProbability factor * $28,800 = %d cents, want %d cents", viaExportCents, wantCents)
	}
}
