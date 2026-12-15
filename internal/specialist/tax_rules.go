package specialist

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
)

//go:embed tax-rules-2026.json
var taxRuleData []byte

type taxRules struct {
	SchemaVersion          int               `json:"schemaVersion"`
	RulesVersion           string            `json:"rulesVersion"`
	DefaultTaxYear         int               `json:"defaultTaxYear"`
	SupportedTaxYears      []int             `json:"supportedTaxYears"`
	Sources                map[string]string `json:"sources"`
	Figures                map[string]any    `json:"figures"`
	OrdinaryIncomeBrackets map[string]any    `json:"ordinaryIncomeBrackets"`
	UniformLifetime        struct {
		Years []int
		Ages  map[string]any
	} `json:"uniformLifetime"`
}

type RuleInfo struct {
	RulesVersion      string   `json:"rulesVersion"`
	DefaultTaxYear    int      `json:"defaultTaxYear"`
	SupportedTaxYears []int    `json:"supportedTaxYears"`
	FigureYears       []int    `json:"figureYears"`
	Parameters        []string `json:"parameters"`
}

var ruleInfo RuleInfo
var taxSources map[string]string

// SupportedTaxYears returns the calculation years reviewed for this binary.
func SupportedTaxYears() []int { return append([]int(nil), ruleInfo.SupportedTaxYears...) }

// TaxRulesInfo describes the reviewed rule tables compiled into this binary.
func TaxRulesInfo() RuleInfo {
	info := ruleInfo
	info.SupportedTaxYears = SupportedTaxYears()
	info.FigureYears = append([]int(nil), info.FigureYears...)
	info.Parameters = append([]string(nil), info.Parameters...)
	return info
}

// JSON uses a null upper bound for the open-ended final bracket.
func expandTaxBounds(node any) {
	switch n := node.(type) {
	case map[string]any:
		for key, entry := range n {
			if entry == nil && (key == "upTo" || key == "high") {
				n[key] = positiveInfinity
			} else {
				expandTaxBounds(entry)
			}
		}
	case []any:
		for _, entry := range n {
			expandTaxBounds(entry)
		}
	}
}

func loadTaxRules() {
	var rules taxRules
	if err := json.Unmarshal(taxRuleData, &rules); err != nil {
		panic(err)
	}
	if rules.SchemaVersion != 1 {
		panic("unsupported embedded tax rule format")
	}
	ruleInfo = RuleInfo{RulesVersion: rules.RulesVersion, DefaultTaxYear: rules.DefaultTaxYear, SupportedTaxYears: rules.SupportedTaxYears}
	supported := arrayOf()
	for _, year := range rules.SupportedTaxYears {
		supported.items = append(supported.items, float64(year))
	}
	engine_meta_SUPPORTED_TAX_YEARS = supported
	engine_meta_DEFAULT_TAX_YEAR = float64(rules.DefaultTaxYear)
	engine_meta_RULES_VERSION = rules.RulesVersion
	rmd := map[string]any{}
	for _, year := range rules.UniformLifetime.Years {
		rmd[strconv.Itoa(year)] = rules.UniformLifetime.Ages
	}
	rules.Figures["rmd_uniform_lifetime"] = rmd
	seen := map[int]bool{}
	taxSources = rules.Sources
	for name, param := range rules.Figures {
		ruleInfo.Parameters = append(ruleInfo.Parameters, name)
		for y := range param.(map[string]any) {
			year, err := strconv.Atoi(y)
			if err != nil {
				panic(err)
			}
			if !seen[year] {
				ruleInfo.FigureYears = append(ruleInfo.FigureYears, year)
				seen[year] = true
			}
		}
	}
	sort.Ints(ruleInfo.FigureYears)
	sort.Strings(ruleInfo.Parameters)
	expandTaxBounds(rules.Figures)
	expandTaxBounds(rules.OrdinaryIncomeBrackets)
	tax_figures_TAX_FIGURES = fromPlain(rules.Figures)
	federal_tax_BRACKETS_2026 = fromPlain(rules.OrdinaryIncomeBrackets)
}

// TaxFigure returns a fresh JSON-compatible description including its source
// locator. Bracket incomes use inclusive lower and exclusive upper bounds.
func TaxFigure(parameter string, year int, qualifier string, income *float64) (map[string]any, error) {
	if income != nil && (math.IsNaN(*income) || math.IsInf(*income, 0) || *income < 0) {
		return nil, errors.New("income must be a nonnegative finite number")
	}
	parameterData := get(tax_figures_TAX_FIGURES, parameter)
	if nullish(parameterData) {
		return nil, fmt.Errorf("unknown tax figure %q; run planfi data tax to list parameters", parameter)
	}
	record := get(parameterData, strconv.Itoa(year))
	if nullish(record) {
		return nil, fmt.Errorf("no published %s entry in this release for %d", parameter, year)
	}
	if isUndefined(get(record, "value")) {
		if qualifier == "" {
			return nil, fmt.Errorf("choose a qualifier from %v", keys(record))
		}
		record = get(record, qualifier)
		if nullish(record) {
			return nil, fmt.Errorf("no %s entry for %s in %d", parameter, qualifier, year)
		}
	} else if qualifier != "" {
		return nil, errors.New("this scalar figure takes no qualifier")
	}
	if rows, ok := record.(*array); ok {
		if income == nil {
			return nil, errors.New("supply an income to select a bracket")
		}
		var selected value = undefined
		for _, row := range rows.items {
			if number(get(row, "low")) <= *income && *income < number(get(row, "high")) {
				selected = row
				break
			}
		}
		if nullish(selected) {
			return nil, errors.New("income lies outside the available brackets")
		}
		record = selected
	} else if income != nil {
		return nil, errors.New("income is only used for bracket tables")
	}
	out := plain(record).(map[string]any)
	out["sourceLocator"] = taxSources[text(get(record, "citation"))]
	out["parameter"] = parameter
	out["year"] = year
	if qualifier != "" {
		out["qualifier"] = qualifier
	}
	return out, nil
}

// Table4MortalityProbability returns the 2026 IRS unisex mortality probability
// q_x from 26 CFR §1.401(a)(9)-9(e) Table 4 (embedded as
// sepp_mortality_probability) for attained ages 0..120, and (0, false) outside
// [0, 120].
func Table4MortalityProbability(age int) (float64, bool) {
	if age < 0 || age > 120 {
		return 0, false
	}
	table := get(get(tax_figures_TAX_FIGURES, "sepp_mortality_probability"), "2026")
	if nullish(table) {
		return 0, false
	}
	entry := get(table, strconv.Itoa(age))
	if nullish(entry) {
		return 0, false
	}
	val := get(entry, "value")
	if nullish(val) {
		return 0, false
	}
	return number(val), true
}

// singleLifeAnnuityFactor discounts each surviving end-of-year payment under
// IRS Notice 2022-6 using Table 4 of 26 CFR 1.401(a)(9)-9.
func singleLifeAnnuityFactor(age, year int, rate float64) float64 {
	table := get(get(tax_figures_TAX_FIGURES, "sepp_mortality_probability"), strconv.Itoa(year))
	discountedSurvival, factor := 1.0, 0.0
	for attained := age; attained <= 120; attained++ {
		mortality := number(get(get(table, strconv.Itoa(attained)), "value"))
		discountedSurvival *= (1 - mortality) / (1 + rate)
		factor += discountedSurvival
	}
	return factor
}

// Marketplace coverage in 2026 uses the poverty guidelines published in 2025.
func marketplacePovertyLine(state string, people int) float64 {
	base, additional := 15650, 5500
	switch state {
	case "AK":
		base, additional = 19550, 6880
	case "HI":
		base, additional = 17990, 6330
	}
	return float64(base + (people-1)*additional)
}

// Form 8962 worksheet 2 tests the upper cliff before dropping fractional
// percentages. IRS Rev. Proc. 2025-25 sets the bands for the 2026 edition.
func marketplaceContributionRate(percent float64) value {
	if percent < 100 || percent > 400 {
		return nil
	}
	whole := math.Floor(percent + 1e-10)
	for _, band := range [][4]float64{{100, 133, .021, .021}, {133, 150, .0314, .0419}, {150, 200, .0419, .066}, {200, 250, .066, .0844}, {250, 300, .0844, .0996}} {
		if whole < band[1] {
			rate := band[2] + (whole-band[0])/(band[1]-band[0])*(band[3]-band[2])
			return math.Round(rate*10000) / 10000
		}
	}
	return .0996
}

type medicareIncomeTier struct {
	index, people int
	b, d, annual  float64
	next          value
}

// The registry stores whole-dollar filing thresholds. Below the final tier,
// an income one cent above the published ceiling crosses it. The top tier
// starts at its stated income, so its last safe amount is one cent below.
func medicareTier(magi float64, status string) medicareIncomeTier {
	return medicareTierForYear(magi, status, 2026)
}

func medicareTierForYear(magi float64, status string, premiumYear int) medicareIncomeTier {
	qual, people := "single", 1
	if status == "married_joint" {
		qual, people = "mfj", 2
	}
	table := func(name string) []value {
		return elements(get(get(get(tax_figures_TAX_FIGURES, name), strconv.Itoa(premiumYear)), qual))
	}
	b, d := table("irmaa_part_b"), table("irmaa_part_d_adjustment")
	tier := medicareIncomeTier{people: people}
	for i := 1; i < len(b); i++ {
		safe := number(get(b[i], "low")) - 1
		if i == len(b)-1 {
			safe = number(get(b[i], "low")) - 0.01
		}
		if magi <= safe {
			tier.next = safe
			break
		}
		tier.index = i
	}
	tier.b = quotedCents(float64(people) * (number(get(b[tier.index], "value")) - number(get(b[0], "value"))))
	tier.d = quotedCents(float64(people) * number(get(d[tier.index], "value")))
	tier.annual = quotedCents(12 * (tier.b + tier.d))
	return tier
}

// RMDExcisePenaltyRatesBps returns the IRC §4974(a) standard shortfall excise
// penalty rate (2500 bps, loaded from tax-rules-2026.json) and the IRC §4974(e)
// timely-corrected rate (1000 bps).
func RMDExcisePenaltyRatesBps() (standardBps, timelyCorrectedBps int64, err error) {
	fig, err := TaxFigure("rmd_excise_penalty", 2026, "", nil)
	if err != nil {
		return 0, 0, err
	}
	val, ok := fig["value"].(float64)
	if !ok || val <= 0 || val > 100 {
		return 0, 0, fmt.Errorf("invalid rmd_excise_penalty figure: %v", fig["value"])
	}
	return int64(val*100 + 0.5), 1000, nil
}
