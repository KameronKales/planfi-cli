// Package validation applies the same input defaults, type checks, and object
// key policy of the PlanFi model and calculator schemas in schemas.json.
package validation

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/retirement"
)

//go:embed schemas.json
var snapshot []byte

type field struct {
	Name   string
	Schema int
}

func (f *field) UnmarshalJSON(data []byte) error {
	var pair [2]json.RawMessage
	if err := json.Unmarshal(data, &pair); err != nil {
		return err
	}
	if err := json.Unmarshal(pair[0], &f.Name); err != nil {
		return err
	}
	return json.Unmarshal(pair[1], &f.Schema)
}

type node struct {
	fieldNames map[string]bool
	Kind       string
	Fields     []field
	Inner      int
	Children   []int
	Default    any
	IDPrefix   string
	Catchall   *int
	Values     []any
	Checks     []check
}
type check struct {
	Kind      string
	Value     float64
	Inclusive bool
	Message   string
	Path      []string
}

var schemas struct {
	Calculators []string
	Names       map[string]int
	Nodes       []node
}

func init() {
	if err := json.Unmarshal(snapshot, &schemas); err != nil {
		panic(err)
	}
	for i := range schemas.Nodes {
		n := &schemas.Nodes[i]
		if n.Kind == "object" {
			n.fieldNames = make(map[string]bool, len(n.Fields))
			for _, field := range n.Fields {
				n.fieldNames[field.Name] = true
			}
		}
	}
}

// Error represents an invalid caller input. The household API maps a schema
// error to HTTP 400, independently of the error's more detailed field path.
type Error struct{ Path, Message string }

// InputPointer translates the schema's field and array indices for API callers.
func (e *Error) InputPointer() string {
	if e.Path == "" {
		return ""
	}
	fields := strings.FieldsFunc(e.Path, func(r rune) bool { return r == '.' || r == '[' || r == ']' })
	var pointer strings.Builder
	for _, field := range fields {
		pointer.WriteByte('/')
		pointer.WriteString(contractjson.Escape(field))
	}
	return pointer.String()
}

func (e *Error) Is(target error) bool { return target == contractjson.ErrInvalidInput }

func (e *Error) Error() string {
	if e.Path == "" {
		return e.Message
	}
	return e.Path + ": " + e.Message
}
func invalid(path, format string, args ...any) error {
	return &Error{path, fmt.Sprintf(format, args...)}
}

// IsCalculator distinguishes the public calculation registry from the named
// internal schemas used to validate nested model and routine inputs.
func IsCalculator(name string) bool {
	_, present := slices.BinarySearch(schemas.Calculators, name)
	return present
}

// Parse validates raw JSON and returns a fresh, normalized JSON-compatible value.
func Parse(name string, raw json.RawMessage, supportedTaxYears ...int) (any, error) {
	var input any
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, &Error{"", err.Error()}
	}
	return (parser{supportedTaxYears: supportedTaxYears}).normalize(name, input)
}

// ParseStructure validates schema structure, types, ranges and cross-field
// invariants while deferring optional financial-election omissions to callers
// that report insufficient_input instead of invalid_input.
func ParseStructure(name string, raw json.RawMessage, supportedTaxYears ...int) (any, error) {
	var input any
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, &Error{"", err.Error()}
	}
	return (parser{supportedTaxYears: supportedTaxYears, allowFinancialOmission: true}).normalize(name, input)
}

// Normalize accepts values produced by encoding/json (numbers are float64).
// Optional fields are absent, declared defaults are applied only when a field
// is missing and unrecognized keys are stripped or rejected per source schema.
func Normalize(name string, input any) (any, error) {
	return (parser{}).normalize(name, input)
}

func (p parser) normalize(name string, input any) (any, error) {
	id, ok := schemas.Names[name]
	if !ok {
		return nil, fmt.Errorf("unknown PlanFi schema %q", name)
	}
	return p.node(id, input, true, "")
}

func childPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}
func copyDefault(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, el := range x {
			out[i] = copyDefault(el)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, el := range x {
			out[k] = copyDefault(el)
		}
		return out
	default:
		return v
	}
}

type absent struct{}

// Calculator inputs are closed objects. Internal model normalization retains its
// source-schema key policy for legacy imports and internal calculation calls.
type parser struct {
	calculator             bool
	supportedTaxYears      []int
	allowFinancialOmission bool
}

func ParseCalculator(name string, raw json.RawMessage, supportedTaxYears []int) (any, error) {
	if !IsCalculator(name) {
		return nil, invalid("", "unknown calculator %q", name)
	}
	input, err := contractjson.ReadValue(json.NewDecoder(bytes.NewReader(raw)))
	if err != nil {
		return nil, err
	}
	return (parser{calculator: true, supportedTaxYears: supportedTaxYears}).node(schemas.Names[name], input, true, "")
}

// CalculatorTaxYearField returns the declared name of the calculator's tax
// year selector. A fixed-schedule calculator has no selector.
func CalculatorTaxYearField(name string) string {
	for _, field := range schemas.Nodes[schemas.Names[name]].Fields {
		if field.Name == "taxYear" || field.Name == "tax_year" {
			return field.Name
		}
	}
	return ""
}

func (p parser) node(id int, v any, present bool, path string) (any, error) {
	// Embedded plans used the canonical plan decoder before reaching this
	// parser, including its validation of optional evidence records.
	if p.calculator && id == schemas.Names["NetWorthInputSchema"] {
		p.calculator = false
	}
	s := &schemas.Nodes[id]
	switch s.Kind {
	case "optional":
		if !present {
			// ZodOptional forwards an absent value to an inner default.
			if schemas.Nodes[s.Inner].Kind == "default" {
				return p.node(s.Inner, nil, false, path)
			}
			return absent{}, nil
		}
		return p.node(s.Inner, v, true, path)
	case "default":
		if !present {
			if s.IDPrefix != "" {
				// Nine random base-36 digits, including any leading zeros.
				id := strconv.FormatUint(rand.Uint64N(101559956668416), 36)
				return s.IDPrefix + "-" + strings.Repeat("0", 9-len(id)) + id, nil
			}
			return copyDefault(s.Default), nil
		}
		return p.node(s.Inner, v, true, path)
	case "nullable":
		if present && v == nil {
			return nil, nil
		}
		return p.node(s.Inner, v, present, path)
	}
	if !present {
		return nil, invalid(path, "Required input is missing")
	}
	var result any
	switch s.Kind {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return nil, invalid(path, "Expected object")
		}
		o := make(map[string]any, len(s.Fields))
		if p.calculator || s.Catchall != nil {
			var unknown []string
			for key := range m {
				if !s.fieldNames[key] {
					unknown = append(unknown, key)
				}
			}
			sort.Strings(unknown)
			for _, key := range unknown {
				fieldPath := childPath(path, key)
				if s.Catchall == nil || schemas.Nodes[*s.Catchall].Kind == "never" {
					return nil, invalid(fieldPath, "unrecognized field %q", key)
				}
				el, err := p.node(*s.Catchall, m[key], true, fieldPath)
				if err != nil {
					return nil, err
				}
				o[key] = el
			}
		}
		for _, f := range s.Fields {
			e, found := m[f.Name]
			parsed, err := p.node(f.Schema, e, found, childPath(path, f.Name))
			if err != nil {
				return nil, err
			}
			if _, empty := parsed.(absent); !empty {
				if len(p.supportedTaxYears) > 0 && (f.Name == "taxYear" || f.Name == "tax_year") {
					year := parsed.(float64)
					if year != float64(int(year)) || !slices.Contains(p.supportedTaxYears, int(year)) {
						return nil, invalid(childPath(path, f.Name), "unsupported calculation year %g; supported years: %v", year, p.supportedTaxYears)
					}
				}
				o[f.Name] = parsed
			}
		}
		if same, ok := o["saleInDistributionYear"].(bool); ok {
			years := o["expectedHoldYears"].(float64)
			if years == 0 && !same || years >= 1 && same {
				return nil, invalid(childPath(path, "saleInDistributionYear"), "choose a sale year consistent with the holding period")
			}
		}
		if age, ok := o["ageInSeparationYear"].(float64); ok {
			if age != math.Trunc(age) || age > math.Floor(o["ageAtDistribution"].(float64))+1 || o["separatedFromService"] == false {
				return nil, invalid(childPath(path, "ageInSeparationYear"), "enter the whole age reached in a separation year on or before distribution")
			}
		}
		if payments, ok := o["estimatedPayments"].([]any); ok {
			if _, present := o["paymentsMade"]; present {
				return nil, invalid(childPath(path, "paymentsMade"), "supply dated payments or an aggregate, not both")
			}
			year := 2026
			if supplied, ok := o["taxYear"].(float64); ok {
				year = int(supplied)
			}
			for i, item := range payments {
				p := item.(map[string]any)
				date, err := time.Parse(time.DateOnly, p["date"].(string))
				if err != nil || date.Year() < year {
					return nil, invalid(childPath(path, fmt.Sprintf("estimatedPayments[%d].date", i)), "supply a valid date on or after January 1 of the tax year")
				}
			}
		}
		if id == schemas.Names["Account529OptimizationSchema"] {
			if err := validate529Rollover(m, o, path); err != nil {
				return nil, err
			}
		}
		if id == schemas.Names["RmdProjectionSchema"] {
			year := 2026
			if y, ok := o["taxYear"].(float64); ok {
				year = int(y)
			}
			if err := validateRMDBeneficiary(o, year, path); err != nil {
				return nil, err
			}
			if o["beneficiary"] != nil && o["birthYear"] != nil && year-int(o["currentAge"].(float64)) != int(o["birthYear"].(float64)) {
				return nil, invalid(childPath(path, "birthYear"), "use the owner's birth year consistent with the age reached during the tax year")
			}
		}
		if id == schemas.Names["NetWorthInputSchema"] {
			if err := validateSurvivorPayoffs(o, path); err != nil {
				return nil, err
			}
			if err := validateMortgageInsurance(o, path); err != nil {
				return nil, err
			}
			if err := validateBudgetExpenses(o, path); err != nil {
				return nil, err
			}
			if rmd, ok := o["householdRmd"].(map[string]any); ok {
				if err := validateHouseholdRMD(rmd, o, m["cash"], childPath(path, "householdRmd"), p.allowFinancialOmission); err != nil {
					return nil, err
				}
			}
			if benefits, ok := o["householdBenefits"].(map[string]any); ok {
				if err := validateBenefitAccounts(benefits, o, childPath(path, "householdBenefits")); err != nil {
					return nil, err
				}
			}
			if err := resolveBenefitOwners(o, path); err != nil {
				return nil, err
			}
		}
		result = o
	case "array", "tuple":
		a, ok := v.([]any)
		if !ok {
			return nil, invalid(path, "Expected array")
		}
		if s.Kind == "tuple" && len(a) != len(s.Children) {
			return nil, invalid(path, "Expected tuple of length %d", len(s.Children))
		}
		out := make([]any, len(a))
		for i, val := range a {
			schema := s.Inner
			if s.Kind == "tuple" {
				schema = s.Children[i]
			}
			el, err := p.node(schema, val, true, fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return nil, err
			}
			out[i] = el
		}
		result = out
	case "number":
		n, ok := v.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, invalid(path, "Expected finite number")
		}
		result = n
	case "string":
		t, ok := v.(string)
		if !ok {
			return nil, invalid(path, "Expected string")
		}
		result = t
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil, invalid(path, "Expected boolean")
		}
		result = b
	case "enum", "literal":
		found := false
		for _, allowed := range s.Values {
			switch t := v.(type) {
			case string:
				found = t == allowed
			case bool:
				found = t == allowed
			case float64:
				found = t == allowed
			case nil:
				found = allowed == nil
			}
			if found {
				break
			}
		}
		if !found {
			return nil, invalid(path, "Invalid value, expected one of %v", s.Values)
		}
		result = v
	case "union":
		var matchErr error
		for _, option := range s.Children {
			el, err := p.node(option, v, true, path)
			if err == nil {
				return el, nil
			}
			if p.calculator && matchErr == nil {
				if _, lenientErr := (parser{}).node(option, v, true, path); lenientErr == nil {
					matchErr = err
				}
			}
		}
		if matchErr != nil {
			return nil, matchErr
		}
		return nil, invalid(path, "Invalid union input")
	case "unknown":
		result = v
	default:
		return nil, fmt.Errorf("unsupported PlanFi schema kind %q", s.Kind)
	}
	for _, c := range s.Checks {
		if err := applyCheck(c, result, path); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func applyCheck(c check, v any, path string) error {
	var ok bool
	switch c.Kind {
	case "greater_than", "less_than":
		n := v.(float64)
		if c.Kind == "greater_than" {
			ok = n > c.Value || c.Inclusive && n == c.Value
		} else {
			ok = n < c.Value || c.Inclusive && n == c.Value
		}
	case "number_format":
		n := v.(float64)
		ok = math.Trunc(n) == n && math.Abs(n) <= 9007199254740991
	case "min_length", "max_length", "length_equals":
		length := 0
		switch x := v.(type) {
		case string:
			length = len(utf16.Encode([]rune(x)))
		case []any:
			length = len(x)
		}
		switch c.Kind {
		case "min_length":
			ok = float64(length) >= c.Value
		case "max_length":
			ok = float64(length) <= c.Value
		default:
			ok = float64(length) == c.Value
		}
	case "custom":
		accepted, err := refine(c.Message, v.(map[string]any))
		if err != nil {
			return err
		}
		ok = accepted
	case "phaseOrder":
		items := v.([]any)
		for i := 1; i < len(items); i++ {
			previous := items[i-1].(map[string]any)["startAge"].(float64)
			age := items[i].(map[string]any)["startAge"].(float64)
			if age <= previous {
				return invalid(fmt.Sprintf("%s[%d].startAge", path, i), "Contribution schedule phases must have strictly ascending startAge (phase %d startAge %g <= phase %d startAge %g)", i, age, i-1, previous)
			}
		}
		return nil
	case "rebalanceInstructions":
		return checkRebalanceInstructions(v.(map[string]any), path)
	case "taxLotSale":
		return CheckTaxLotSale(v.(map[string]any), path, "")
	case "moveOrder":
		m := v.(map[string]any)
		before, hasBefore := m["moveAge"].(float64)
		rows, _ := m["followingMoves"].([]any)
		for i, row := range rows {
			age := row.(map[string]any)["age"].(float64)
			if hasBefore && age <= before {
				return invalid(fmt.Sprintf("%s.followingMoves[%d].age", path, i), "Choose a later age for each move.")
			}
			before, hasBefore = age, true
		}
		return nil
	default:
		return fmt.Errorf("unsupported PlanFi schema check %q", c.Kind)
	}
	if ok {
		return nil
	}
	msg := c.Message
	if msg == "" {
		msg = c.Kind + " constraint " + strconv.FormatFloat(c.Value, 'g', -1, 64) + " failed"
	}
	if len(c.Path) > 0 {
		path = childPath(path, strings.Join(c.Path, "."))
	}
	return invalid(path, "%s", msg)
}

func refine(message string, m map[string]any) (bool, error) {
	number := func(k string) float64 { v, _ := m[k].(float64); return v }
	has := func(k string) bool { _, ok := m[k]; return ok }
	switch message {
	case "At least one consolidation option required":
		return has("personal_loan") || has("balance_transfer"), nil
	case "Pension mode requires lumpSum or pensionMonthly.":
		return m["mode"] != "pension" || has("lumpSum") || has("pensionMonthly"), nil
	case "Annuity mode requires premium or annuityMonthly.":
		return m["mode"] != "annuity" || has("premium") || has("annuityMonthly"), nil
	case "QLAC requires annuityStartAge >= currentAge (max 85).":
		return m["isQLAC"] != true || number("annuityStartAge") >= number("currentAge"), nil
	case "lifeExpectancy must exceed claimAge":
		return number("lifeExpectancy") > number("claimAge"), nil
	case "payoutStartAge must be >= currentAge":
		return number("payoutStartAge") >= number("currentAge"), nil
	case "MYGA requires mygaRate":
		return m["productType"] != "MYGA" || has("mygaRate"), nil
	case "FIA/RILA requires capRate or participationRate":
		return !slices.Contains([]any{"FIA", "RILA"}, m["productType"]) || has("capRate") || has("participationRate"), nil
	case "Cash-out refinance requires newRate and newTermMonths.":
		return m["mode"] != "cash_out_refi" || has("newRate") && has("newTermMonths"), nil
	case "Reverse mortgage requires lifeExpectancy > borrowerAge.":
		return m["mode"] != "reverse_mortgage" || number("lifeExpectancy") > number("borrowerAge"), nil
	case "spendSchedule length must equal years":
		return !has("spendSchedule") || float64(len(m["spendSchedule"].([]any))) == number("years"), nil
	case "apySchedule length must equal rungs":
		return !has("apySchedule") || float64(len(m["apySchedule"].([]any))) == number("rungs"), nil
	case "retirementAge must be greater than currentAge":
		return number("retirementAge") > number("currentAge"), nil
	case "distributionStartAge must be >= currentAge.":
		return number("distributionStartAge") >= number("currentAge"), nil
	case "Target allocation percentages must sum to ~1 (100%).":
		total := 0.0
		for _, target := range m["targets"].([]any) {
			total += target.(map[string]any)["targetPct"].(float64)
		}
		return math.Abs(total-1) <= 0.001, nil
	case "fiveYearPercent + fifteenYearPercent must be <= 1":
		return number("fiveYearPercent")+number("fifteenYearPercent") <= 1, nil
	default:
		return false, fmt.Errorf("unsupported PlanFi refinement %q", message)
	}
}

// CalculatorNames lists the supported calculators in alphabetical order.
func CalculatorNames() []string { return slices.Clone(schemas.Calculators) }

// Describe returns the reachable field definitions, bounds, and defaults. Node
// references follow the same indices that Parse uses during validation.
func Describe(name string) (any, error) {
	id, ok := schemas.Names[name]
	if !ok {
		return nil, fmt.Errorf("unknown input schema %q", name)
	}
	var raw struct{ Nodes []json.RawMessage }
	if err := json.Unmarshal(snapshot, &raw); err != nil {
		return nil, err
	}
	definitions := map[int]json.RawMessage{}
	var visit func(int)
	visit = func(i int) {
		if _, ok := definitions[i]; ok {
			return
		}
		definitions[i] = raw.Nodes[i]
		n := schemas.Nodes[i]
		switch n.Kind {
		case "array", "optional", "default", "nullable":
			visit(n.Inner)
		}
		for _, f := range n.Fields {
			visit(f.Schema)
		}
		for _, child := range n.Children {
			visit(child)
		}
		if n.Catchall != nil {
			visit(*n.Catchall)
		}
	}
	visit(id)
	return map[string]any{"name": name, "root": id, "definitions": definitions}, nil
}

// Contributions and withdrawals use inclusive calendar-year ranges. Earlier
// start dates are allowed when the household has already begun a schedule.
func validateSeniorFilers(policy, status any, year float64, path string) error {
	if policy == nil {
		return nil
	}
	dates := policy.(map[string]any)["taxpayerBirthDates"].([]any)
	want := 1
	if status == "married_joint" {
		want = 2
	}
	if len(dates) != want {
		return invalid(path+".taxpayerBirthDates", "enter %d taxpayer birth date(s) for this filing status", want)
	}
	for i, v := range dates {
		date, err := time.Parse("2006-01-02", v.(string))
		if err != nil || date.Year() < 1 || date.Year() > int(year) {
			return invalid(fmt.Sprintf("%s.taxpayerBirthDates[%d]", path, i), "enter a valid birth date by the tax year")
		}
	}
	return nil
}

func validateHouseholdRMD(rmd, plan map[string]any, rawCash any, path string, allowFinancialOmission bool) error {
	if err := validateEarningsTest(rmd, plan, path); err != nil {
		return err
	}
	if err := validateMarketplace(rmd, plan, path, allowFinancialOmission); err != nil {
		return err
	}
	if err := validateMedicareSurcharges(rmd, path, allowFinancialOmission); err != nil {
		return err
	}
	checkRange := func(schedule map[string]any, schedulePath string) error {
		if schedule["endYear"].(float64) < schedule["startYear"].(float64) {
			return invalid(childPath(schedulePath, "endYear"), "end year must be at or after start year")
		}
		return nil
	}
	if err := validateSeniorFilers(rmd["seniorDeductions"], rmd["filingStatus"], rmd["firstCalendarYear"].(float64), path+".seniorDeductions"); err != nil {
		return err
	}
	checkFunding := func(policy, income any, field string) error {
		if policy == nil {
			return nil
		}
		cash, _ := rawCash.(map[string]any)
		observation, _ := cash["budgetObservation"].(map[string]any)
		if observation != nil {
			first := fmt.Sprintf("%04d-01-01", int(rmd["firstCalendarYear"].(float64)))
			asOf, _ := observation["asOf"].(string)
			if asOf > first || asOf == first && observation["kind"] != "opening" {
				return invalid("cash.budgetObservation.asOf", "Budget %v cash dated %s overlaps the income-tax forecast starting %s; use an earlier close or the opening balance on %s", observation["kind"], asOf, first, first)
			}
		}
		funding := policy.(map[string]any)
		if funding["incomeBasis"] == "gross" && funding["annualFederalWithholding"].(float64) > income.(float64) {
			return invalid(field+".annualFederalWithholding", "withholding cannot exceed gross ordinary income")
		}
		return nil
	}
	if err := checkFunding(rmd["incomeTaxFunding"], rmd["otherOrdinaryIncome"], path+".incomeTaxFunding"); err != nil {
		return err
	}
	years := make(map[float64]bool)
	overrides, _ := rmd["annualTaxAssumptions"].([]any)
	for i, item := range overrides {
		row := item.(map[string]any)
		year := row["year"].(float64)
		field := fmt.Sprintf("%s.annualTaxAssumptions[%d]", path, i)
		if year < rmd["firstCalendarYear"].(float64) || years[year] {
			return invalid(childPath(field, "year"), "select a unique year on or after the first projection year")
		}
		status := row["filingStatus"]
		if status == nil {
			status = rmd["filingStatus"]
		}
		policy := row["seniorDeductions"]
		if policy == nil {
			policy = rmd["seniorDeductions"]
		}
		if err := validateSeniorFilers(policy, status, year, field+".seniorDeductions"); err != nil {
			return err
		}
		funding := row["incomeTaxFunding"]
		if funding == nil {
			funding = rmd["incomeTaxFunding"]
		}
		income := row["otherOrdinaryIncome"]
		if income == nil {
			income = rmd["otherOrdinaryIncome"]
		}
		if err := checkFunding(funding, income, field+".incomeTaxFunding"); err != nil {
			return err
		}
		if row["filingStatus"] == nil && row["otherOrdinaryIncome"] == nil && row["seniorDeductions"] == nil && row["incomeTaxFunding"] == nil {
			return invalid(field, "supply filing status, ordinary income, income tax funding or senior deductions for this year")
		}
		years[year] = true
	}
	accounts := rmd["accounts"].([]any)
	basisOwners := map[string]bool{}
	ownerBirth := map[string]float64{}
	for i, raw := range accounts {
		account := raw.(map[string]any)
		owner, _ := account["ownerId"].(string)
		field := fmt.Sprintf("%s.accounts[%d]", path, i)
		firstYear := int(rmd["firstCalendarYear"].(float64))
		if err := validateRMDBeneficiary(account, firstYear, field); err != nil {
			return err
		}
		if err := validateRMDEvents(account, plan, firstYear, field); err != nil {
			return err
		}
		if _, ok := account["ownerId"]; ok {
			if strings.TrimSpace(owner) == "" {
				return invalid(field+".ownerId", "use a nonblank owner ID")
			}
			birth := account["birthYear"].(float64)
			if previous, ok := ownerBirth[owner]; ok && previous != birth {
				return invalid(field+".ownerId", "an owner's accounts must agree on birth year")
			}
			ownerBirth[owner] = birth
		}
		if account["openingNondeductibleBasis"] != nil {
			if owner == "" || basisOwners[owner] {
				return invalid(field+".openingNondeductibleBasis", "enter total prior-year basis once per named owner")
			}
			basisOwners[owner] = true
		}
	}
	if len(basisOwners) > 0 && !allowFinancialOmission {
		for i, raw := range accounts {
			owner, _ := raw.(map[string]any)["ownerId"].(string)
			if !basisOwners[owner] {
				return invalid(fmt.Sprintf("%s.accounts[%d].ownerId", path, i), "when modeling basis, identify every owner and supply each owner's complete opening basis, including zero")
			}
		}
	}
	spouseBirths := map[string]string{}
	seen := make(map[string]bool)
	links := make(map[string]bool)
	earners, _ := plan["earners"].([]any)
	for i, raw := range rmd["accounts"].([]any) {
		account := raw.(map[string]any)
		accountPath := fmt.Sprintf("%s.accounts[%d]", path, i)
		if b, ok := account["beneficiary"].(map[string]any); ok && b["designation"] == "sole_spouse" {
			id, date := b["spouseId"].(string), b["spouseBirthDate"].(string)
			birth, _ := time.Parse(time.DateOnly, date)
			previous, known := spouseBirths[id]
			ownerYear, isOwner := ownerBirth[id]
			if (known && previous != date) || (isOwner && ownerYear != float64(birth.Year())) {
				return invalid(accountPath+".beneficiary.spouseBirthDate", "use a consistent birth date for this person across all accounts and ownership roles")
			}
			spouseBirths[id] = date
		}
		birth := account["birthYear"].(float64)
		firstYear := rmd["firstCalendarYear"].(float64)
		if account["deferFirstRmd"] == true && int(firstYear-birth) > retirement.RMDStartAge(birth) {
			return invalid(childPath(accountPath, "deferFirstRmd"), "start the projection by the owner's first required distribution year to model deferral")
		}
		if birth > firstYear {
			return invalid(childPath(accountPath, "birthYear"), "owner must be born by the first projection year")
		}
		if id, ok := account["id"].(string); ok {
			if strings.TrimSpace(id) == "" || seen[id] {
				return invalid(childPath(accountPath, "id"), "account id must be nonblank and unique")
			}
			seen[id] = true
		}
		if owner, ok := account["sourceEarnerId"].(string); ok {
			matches := 0
			for _, raw := range earners {
				if raw.(map[string]any)["id"] == owner {
					matches++
				}
			}
			if strings.TrimSpace(owner) == "" || matches != 1 || links[owner] {
				return invalid(childPath(accountPath, "sourceEarnerId"), "must identify one unique earner and may fund only one linked account")
			}
			links[owner] = true
		}
		contributions, _ := account["contributions"].([]any)
		for j, schedule := range contributions {
			period := schedule.(map[string]any)
			schedulePath := fmt.Sprintf("%s.contributions[%d]", accountPath, j)
			if base, ok := period["amountBaseYear"].(float64); ok && base > period["startYear"].(float64) {
				return invalid(childPath(schedulePath, "amountBaseYear"), "base year must be at or before start year")
			}
			if err := checkRange(period, schedulePath); err != nil {
				return err
			}
		}
	}
	sourceOwners := map[string]string{}
	for _, raw := range accounts {
		a := raw.(map[string]any)
		id, _ := a["id"].(string)
		owner, _ := a["ownerId"].(string)
		if id != "" {
			sourceOwners[id] = owner
		}
	}
	destOwners := map[string]string{}
	roth, _ := rmd["rothAccounts"].([]any)
	for i, raw := range roth {
		a := raw.(map[string]any)
		id, owner := a["id"].(string), a["ownerId"].(string)
		if strings.TrimSpace(id) == "" || strings.TrimSpace(owner) == "" || seen[id] {
			return invalid(fmt.Sprintf("%s.rothAccounts[%d]", path, i), "use a distinct account ID and a named owner")
		}
		seen[id] = true
		destOwners[id] = owner
	}
	if err := validateQCDs(rmd, path, sourceOwners, ownerBirth); err != nil {
		return err
	}
	if err := validateWithdrawalOrder(rmd, path, sourceOwners, destOwners, ownerBirth); err != nil {
		return err
	}
	transfers, _ := rmd["conversions"].([]any)
	for i, raw := range transfers {
		a := raw.(map[string]any)
		source, dest := sourceOwners[a["sourceId"].(string)], destOwners[a["destinationId"].(string)]
		if source == "" || source != dest || a["year"].(float64) < rmd["firstCalendarYear"].(float64) {
			return invalid(fmt.Sprintf("%s.conversions[%d]", path, i), "select a traditional and Roth IRA with the same named owner and a month on or after forecast start")
		}
	}
	if w, ok := rmd["withdrawals"].(map[string]any); ok {
		return checkRange(w, childPath(path, "withdrawals"))
	}
	return nil
}
