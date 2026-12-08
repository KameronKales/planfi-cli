package planning

import (
	"encoding/csv"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// Shared CSV DoS bounds and monetary limits (reused by brokerage statement parsers).
const (
	csvMaxBytes       = 4 << 20
	csvMaxColumns     = 64
	csvMaxRows        = 100000
	csvMaxAmountCents = 10000000000
)

// BankCSVPresetInfo describes a built-in USD bank or credit-card CSV preset.
type BankCSVPresetInfo struct {
	Name                   string     `json:"name"`
	Institution            string     `json:"institution"`
	AccountType            string     `json:"accountType"`
	DateFormat             string     `json:"dateFormat"`
	InvertAmountSign       bool       `json:"invertAmountSign"`
	SupportsRunningBalance bool       `json:"supportsRunningBalance"`
	NativeReferenceColumn  string     `json:"nativeReferenceColumn,omitempty"`
	RequiredHeaders        []string   `json:"requiredHeaders"`
	AutoDetectSignatures   [][]string `json:"autoDetectSignatures"`
}

type bankCSVPresetSpec struct {
	info                 BankCSVPresetInfo
	dateColumn           string
	payeeColumn          string
	amountColumn         string
	debitColumn          string
	creditColumn         string
	runningBalanceColumn string
	runningBalanceOrder  string
	stripQuotedReference bool
}

// Built-in presets in deterministic alphabetical Name order.
var bankCSVPresets = []bankCSVPresetSpec{
	{
		info: BankCSVPresetInfo{
			Name:                  "amex-card",
			Institution:           "American Express",
			AccountType:           "credit-card",
			DateFormat:            "MM/DD/YYYY",
			InvertAmountSign:      true,
			NativeReferenceColumn: "Reference",
			RequiredHeaders:       []string{"Date", "Description", "Amount"},
			AutoDetectSignatures: [][]string{
				{"Date", "Description", "Amount", "Card Member", "Account #"},
				{"Date", "Description", "Amount", "Extended Details", "Appears On Your Statement As", "Reference"},
			},
		},
		dateColumn:           "Date",
		payeeColumn:          "Description",
		amountColumn:         "Amount",
		stripQuotedReference: true,
	},
	{
		info: BankCSVPresetInfo{
			Name:            "capital-one-card",
			Institution:     "Capital One",
			AccountType:     "credit-card",
			DateFormat:      "YYYY-MM-DD",
			RequiredHeaders: []string{"Transaction Date", "Posted Date", "Card No.", "Description", "Category", "Debit", "Credit"},
			AutoDetectSignatures: [][]string{
				{"Transaction Date", "Posted Date", "Card No.", "Description", "Category", "Debit", "Credit"},
			},
		},
		dateColumn:   "Posted Date",
		payeeColumn:  "Description",
		debitColumn:  "Debit",
		creditColumn: "Credit",
	},
	{
		info: BankCSVPresetInfo{
			Name:            "chase-card",
			Institution:     "Chase",
			AccountType:     "credit-card",
			DateFormat:      "MM/DD/YYYY",
			RequiredHeaders: []string{"Transaction Date", "Post Date", "Description", "Category", "Type", "Amount"},
			AutoDetectSignatures: [][]string{
				{"Transaction Date", "Post Date", "Description", "Category", "Type", "Amount"},
			},
		},
		dateColumn:   "Post Date",
		payeeColumn:  "Description",
		amountColumn: "Amount",
	},
	{
		info: BankCSVPresetInfo{
			Name:                   "chase-checking",
			Institution:            "Chase",
			AccountType:            "deposit",
			DateFormat:             "MM/DD/YYYY",
			SupportsRunningBalance: true,
			RequiredHeaders:        []string{"Details", "Posting Date", "Description", "Amount", "Type", "Balance"},
			AutoDetectSignatures: [][]string{
				{"Details", "Posting Date", "Description", "Amount", "Type", "Balance"},
			},
		},
		dateColumn:           "Posting Date",
		payeeColumn:          "Description",
		amountColumn:         "Amount",
		runningBalanceColumn: "Balance",
		runningBalanceOrder:  "newest_first",
	},
}

// BankCSVPresets returns the built-in bank/card CSV presets in deterministic Name order.
func BankCSVPresets() []BankCSVPresetInfo {
	out := make([]BankCSVPresetInfo, len(bankCSVPresets))
	for i, spec := range bankCSVPresets {
		info := spec.info
		info.RequiredHeaders = append([]string(nil), spec.info.RequiredHeaders...)
		info.AutoDetectSignatures = make([][]string, len(spec.info.AutoDetectSignatures))
		for j, sig := range spec.info.AutoDetectSignatures {
			info.AutoDetectSignatures[j] = append([]string(nil), sig...)
		}
		out[i] = info
	}
	return out
}

func lookupBankCSVPreset(name string) (bankCSVPresetSpec, bool) {
	for _, spec := range bankCSVPresets {
		if spec.info.Name == name {
			return spec, true
		}
	}
	return bankCSVPresetSpec{}, false
}

func trimASCIIWhitespace(s string) string {
	return strings.Trim(s, " \t\r\n")
}

func normalizePresetHeader(raw []string) ([]string, map[string]bool, error) {
	if len(raw) > csvMaxColumns {
		return nil, nil, contractjson.Invalid(fmt.Errorf("CSV header exceeds maximum of %d columns", csvMaxColumns))
	}
	header := make([]string, len(raw))
	for i, col := range raw {
		header[i] = trimASCIIWhitespace(col)
	}
	if len(header) > 0 && header[len(header)-1] == "" {
		header = header[:len(header)-1]
	}
	if len(header) == 0 {
		return nil, nil, contractjson.Invalid(errors.New("CSV header is empty"))
	}
	seen := make(map[string]bool, len(header))
	for i, name := range header {
		if name == "" || seen[name] {
			return nil, nil, contractjson.Invalid(fmt.Errorf("CSV header column %d is empty or duplicated: %q", i+1, name))
		}
		seen[name] = true
	}
	return header, seen, nil
}

func detectPresetFromHeaderSet(headerSet map[string]bool) (bankCSVPresetSpec, error) {
	var matches []bankCSVPresetSpec
	for _, spec := range bankCSVPresets {
		for _, sig := range spec.info.AutoDetectSignatures {
			allPresent := true
			for _, req := range sig {
				if !headerSet[req] {
					allPresent = false
					break
				}
			}
			if allPresent {
				matches = append(matches, spec)
				break
			}
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) == 0 {
		return bankCSVPresetSpec{}, contractjson.Invalid(errors.New("CSV headers did not unambiguously match a built-in bank or credit-card preset; select an explicit csvPreset or supply csvMapping"))
	}
	names := make([]string, len(matches))
	for i, m := range matches {
		names[i] = m.info.Name
	}
	return bankCSVPresetSpec{}, contractjson.Invalid(fmt.Errorf("CSV headers matched multiple built-in presets (%s); select an explicit csvPreset or supply csvMapping", strings.Join(names, ", ")))
}

// DetectBankCSVPreset inspects UTF-8 CSV headers and returns the single unambiguous
// built-in preset name, or an invalid_input error if 0 or >1 presets match.
func DetectBankCSVPreset(statement string) (string, error) {
	if len(statement) > csvMaxBytes {
		return "", contractjson.Invalid(errors.New("statement exceeds 4 MiB"))
	}
	if !utf8.ValidString(statement) || strings.ContainsRune(statement, 0) {
		return "", contractjson.Invalid(errors.New("CSV must contain UTF-8 text without NUL characters"))
	}
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(statement, "\uFEFF")))
	reader.FieldsPerRecord = -1
	rawHeader, err := reader.Read()
	if err != nil {
		return "", contractjson.Invalid(fmt.Errorf("CSV header: %w", err))
	}
	_, headerSet, err := normalizePresetHeader(rawHeader)
	if err != nil {
		return "", err
	}
	spec, err := detectPresetFromHeaderSet(headerSet)
	if err != nil {
		return "", err
	}
	return spec.info.Name, nil
}

func validatePresetOption(q BankStatementRequest) (bankCSVPresetSpec, bool, error) {
	if q.CSVPreset == "auto" {
		return bankCSVPresetSpec{}, true, nil
	}
	spec, ok := lookupBankCSVPreset(q.CSVPreset)
	if !ok {
		return bankCSVPresetSpec{}, false, contractjson.At("csvPreset", fmt.Errorf("unsupported csvPreset %q: use auto, chase-checking, chase-card, amex-card, or capital-one-card", q.CSVPreset))
	}
	if q.CSVRunningBalanceOpening != nil && !spec.info.SupportsRunningBalance {
		return bankCSVPresetSpec{}, false, contractjson.At("csvRunningBalanceOpening", fmt.Errorf("csvRunningBalanceOpening is not supported for preset %q", spec.info.Name))
	}
	return spec, false, nil
}

func resolveBankCSVPreset(q BankStatementRequest, headerSet map[string]bool) (string, BankCSVMapping, bool, error) {
	spec, isAuto, err := validatePresetOption(q)
	if err != nil {
		return "", BankCSVMapping{}, false, err
	}
	if isAuto {
		spec, err = detectPresetFromHeaderSet(headerSet)
		if err != nil {
			return "", BankCSVMapping{}, false, contractjson.At("csvPreset", err)
		}
		if q.CSVRunningBalanceOpening != nil && !spec.info.SupportsRunningBalance {
			return "", BankCSVMapping{}, false, contractjson.At("csvRunningBalanceOpening", fmt.Errorf("csvRunningBalanceOpening is not supported for preset %q", spec.info.Name))
		}
	}
	for _, req := range spec.info.RequiredHeaders {
		if !headerSet[req] {
			return "", BankCSVMapping{}, false, contractjson.Invalid(fmt.Errorf("CSV preset %q requires header %q", spec.info.Name, req))
		}
	}
	mapping := BankCSVMapping{
		AccountType:      spec.info.AccountType,
		Currency:         "USD",
		DateFormat:       spec.info.DateFormat,
		DateColumn:       spec.dateColumn,
		PayeeColumn:      spec.payeeColumn,
		ReferencePolicy:  "review_missing",
		AmountColumn:     spec.amountColumn,
		DebitColumn:      spec.debitColumn,
		CreditColumn:     spec.creditColumn,
		AmountFormat:     "currency",
		InvertAmountSign: spec.info.InvertAmountSign,
	}
	if spec.info.NativeReferenceColumn != "" && headerSet[spec.info.NativeReferenceColumn] {
		mapping.ReferenceColumn = spec.info.NativeReferenceColumn
	}
	if q.CSVRunningBalanceOpening != nil {
		opening := *q.CSVRunningBalanceOpening
		mapping.RunningBalance = &BankCSVRunningBalance{
			Column:  spec.runningBalanceColumn,
			Opening: &opening,
			Order:   spec.runningBalanceOrder,
		}
	}
	return spec.info.Name, mapping, spec.stripQuotedReference, nil
}

func stripExcelQuotedReference(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 3 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

// parseCurrencyCSVAmount implements the shared strict US currency CSV amount grammar
// (planning.csv_currency_amount v1) with exact integer-cent parsing.
func parseCurrencyCSVAmount(raw string, signed bool) (USD, error) {
	for i := 0; i < len(raw); i++ {
		if raw[i] == 0 || raw[i] >= 0x80 {
			return USD{}, contractjson.Invalid(errors.New("currency USD amount must contain ASCII characters only"))
		}
	}
	s := trimASCIIWhitespace(raw)
	if s == "" {
		if !signed {
			return USD{}, nil
		}
		return USD{}, contractjson.Invalid(errors.New("empty USD amount"))
	}

	neg := false
	if strings.HasPrefix(s, "(") || strings.HasSuffix(s, ")") {
		if !signed {
			return USD{}, contractjson.Invalid(errors.New("parenthesized USD amount is not allowed in debit/credit column"))
		}
		if len(s) < 3 || !strings.HasPrefix(s, "(") || !strings.HasSuffix(s, ")") {
			return USD{}, contractjson.Invalid(errors.New("malformed parenthesized USD amount"))
		}
		s = s[1 : len(s)-1]
		neg = true
		if strings.HasPrefix(s, "$") {
			s = s[1:]
		}
		if s == "" || s[0] == '+' || s[0] == '-' || s[0] == '$' || s[0] == '(' || s[0] == ')' || s[0] == ' ' || s[0] == '\t' {
			return USD{}, contractjson.Invalid(errors.New("malformed parenthesized USD amount"))
		}
	} else {
		switch {
		case strings.HasPrefix(s, "-$") || strings.HasPrefix(s, "$-"):
			neg = true
			s = s[2:]
		case strings.HasPrefix(s, "+$") || strings.HasPrefix(s, "$+"):
			s = s[2:]
		case strings.HasPrefix(s, "-"):
			neg = true
			s = s[1:]
		case strings.HasPrefix(s, "+"):
			s = s[1:]
		case strings.HasPrefix(s, "$"):
			s = s[1:]
		}
		if !signed && neg {
			return USD{}, contractjson.Invalid(errors.New("unsupported USD amount or debit/credit sign"))
		}
	}

	if s == "" {
		return USD{}, contractjson.Invalid(errors.New("invalid currency USD amount"))
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b < '0' || b > '9') && b != ',' && b != '.' {
			return USD{}, contractjson.Invalid(errors.New("invalid character in currency USD amount"))
		}
	}

	intPart, fracPart, hasDot := strings.Cut(s, ".")
	if hasDot {
		if len(fracPart) < 1 || len(fracPart) > 2 {
			return USD{}, contractjson.Invalid(errors.New("USD amount must have one or two fractional digits"))
		}
		for i := 0; i < len(fracPart); i++ {
			if fracPart[i] < '0' || fracPart[i] > '9' {
				return USD{}, contractjson.Invalid(errors.New("invalid fractional digits in currency USD amount"))
			}
		}
	}
	if intPart == "" {
		return USD{}, contractjson.Invalid(errors.New("USD amount requires a whole-dollar digit before the decimal point"))
	}

	var digits string
	if strings.ContainsRune(intPart, ',') {
		groups := strings.Split(intPart, ",")
		if len(groups) < 2 || len(groups[0]) < 1 || len(groups[0]) > 3 || groups[0][0] < '1' || groups[0][0] > '9' {
			return USD{}, contractjson.Invalid(errors.New("invalid US comma grouping in currency USD amount"))
		}
		for _, g := range groups[1:] {
			if len(g) != 3 {
				return USD{}, contractjson.Invalid(errors.New("invalid US comma grouping in currency USD amount"))
			}
		}
		digits = strings.ReplaceAll(intPart, ",", "")
	} else {
		if intPart != "0" && (intPart[0] < '1' || intPart[0] > '9') {
			return USD{}, contractjson.Invalid(errors.New("leading zeros are not allowed in currency USD amount"))
		}
		digits = intPart
	}

	canonical := digits
	if neg {
		canonical = "-" + canonical
	}
	if hasDot {
		canonical += "." + fracPart
	}
	m, err := ParseUSD(canonical)
	if err != nil {
		return USD{}, err
	}
	if m.cents > csvMaxAmountCents || m.cents < -csvMaxAmountCents {
		return USD{}, contractjson.Invalid(errors.New("unsupported USD amount or debit/credit sign"))
	}
	return m, nil
}
