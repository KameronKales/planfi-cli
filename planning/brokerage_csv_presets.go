package planning

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const brokeragePresetMaxPreambleRecords = 25

// BrokerageCSVPresetInfo describes a built-in USD brokerage CSV institution preset.
type BrokerageCSVPresetInfo struct {
	Name                 string     `json:"name"`
	Institution          string     `json:"institution"`
	DateFormat           string     `json:"dateFormat"`
	SupportsMultiSection bool       `json:"supportsMultiSection"`
	SweepSymbols         []string   `json:"sweepSymbols"`
	RequiredHeaders      []string   `json:"requiredHeaders"`
	AutoDetectSignatures [][]string `json:"autoDetectSignatures"`
}

type brokerageCSVPresetSpec struct {
	info BrokerageCSVPresetInfo
}

// Built-in brokerage CSV presets in deterministic alphabetical Name order.
var brokerageCSVPresets = []brokerageCSVPresetSpec{
	{
		info: BrokerageCSVPresetInfo{
			Name:                 "fidelity",
			Institution:          "Fidelity",
			DateFormat:           "MM/DD/YYYY",
			SupportsMultiSection: false,
			SweepSymbols:         []string{"SPAXX"},
			RequiredHeaders: []string{
				"Run Date", "Action", "Symbol", "Description",
				"Quantity", "Price ($)", "Commission ($)", "Fees ($)", "Amount ($)",
			},
			AutoDetectSignatures: [][]string{
				{
					"Run Date", "Action", "Symbol", "Description",
					"Quantity", "Price ($)", "Commission ($)", "Fees ($)", "Amount ($)",
				},
			},
		},
	},
	{
		info: BrokerageCSVPresetInfo{
			Name:                 "schwab",
			Institution:          "Charles Schwab",
			DateFormat:           "MM/DD/YYYY",
			SupportsMultiSection: false,
			SweepSymbols:         []string{"SWVXX"},
			RequiredHeaders: []string{
				"Date", "Action", "Symbol", "Description",
				"Quantity", "Price", "Fees & Comm", "Amount",
			},
			AutoDetectSignatures: [][]string{
				{
					"Date", "Action", "Symbol", "Description",
					"Quantity", "Price", "Fees & Comm", "Amount",
				},
			},
		},
	},
	{
		info: BrokerageCSVPresetInfo{
			Name:                 "vanguard",
			Institution:          "Vanguard",
			DateFormat:           "YYYY-MM-DD",
			SupportsMultiSection: true,
			SweepSymbols:         []string{"VMFXX"},
			RequiredHeaders: []string{
				"Account Number", "Trade Date", "Transaction Type",
				"Symbol", "Shares", "Share Price", "Transaction Description", "Investment Name",
			},
			AutoDetectSignatures: [][]string{
				{
					"Account Number", "Trade Date", "Transaction Type",
					"Symbol", "Shares", "Share Price", "Transaction Description", "Investment Name", "Net Amount",
				},
				{
					"Account Number", "Trade Date", "Transaction Type",
					"Symbol", "Shares", "Share Price", "Transaction Description", "Investment Name", "Principal Amount",
				},
				{
					"Account Number", "Investment Name", "Symbol",
					"Shares", "Share Price", "Total Value",
				},
			},
		},
	},
}

// BrokerageCSVPresets returns the built-in brokerage CSV presets in deterministic Name order.
func BrokerageCSVPresets() []BrokerageCSVPresetInfo {
	out := make([]BrokerageCSVPresetInfo, len(brokerageCSVPresets))
	for i, spec := range brokerageCSVPresets {
		info := spec.info
		info.SweepSymbols = append([]string(nil), spec.info.SweepSymbols...)
		info.RequiredHeaders = append([]string(nil), spec.info.RequiredHeaders...)
		info.AutoDetectSignatures = make([][]string, len(spec.info.AutoDetectSignatures))
		for j, sig := range spec.info.AutoDetectSignatures {
			info.AutoDetectSignatures[j] = append([]string(nil), sig...)
		}
		out[i] = info
	}
	return out
}

func lookupBrokerageCSVPreset(name string) (brokerageCSVPresetSpec, bool) {
	for _, spec := range brokerageCSVPresets {
		if spec.info.Name == name {
			return spec, true
		}
	}
	return brokerageCSVPresetSpec{}, false
}

func headerContainsAll(headerSet map[string]bool, required []string) bool {
	for _, col := range required {
		if !headerSet[col] {
			return false
		}
	}
	return true
}

func detectBrokeragePresetFromHeaderSet(headerSet map[string]bool) (brokerageCSVPresetSpec, error) {
	var matches []brokerageCSVPresetSpec
	for _, spec := range brokerageCSVPresets {
		for _, sig := range spec.info.AutoDetectSignatures {
			if headerContainsAll(headerSet, sig) {
				matches = append(matches, spec)
				break
			}
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) == 0 {
		return brokerageCSVPresetSpec{}, contractjson.Invalid(errors.New("CSV headers did not unambiguously match a built-in brokerage preset; select an explicit csvPreset or supply csvMapping"))
	}
	names := make([]string, len(matches))
	for i, m := range matches {
		names[i] = m.info.Name
	}
	return brokerageCSVPresetSpec{}, contractjson.Invalid(fmt.Errorf("CSV headers matched multiple built-in brokerage presets (%s); select an explicit csvPreset or supply csvMapping", strings.Join(names, ", ")))
}

func countNonEmptyCSVCells(rec []string) int {
	n := 0
	for _, cell := range rec {
		if trimASCIIWhitespace(cell) != "" {
			n++
		}
	}
	return n
}

func scanBrokerageCSVHeader(statement string) (*csv.Reader, []string, map[string]bool, error) {
	if len(statement) > csvMaxBytes {
		return nil, nil, nil, contractjson.Invalid(errors.New("statement exceeds 4 MiB"))
	}
	if !utf8.ValidString(statement) || strings.ContainsRune(statement, 0) {
		return nil, nil, nil, contractjson.Invalid(errors.New("CSV must contain UTF-8 text without NUL characters"))
	}
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(statement, "\uFEFF")))
	reader.FieldsPerRecord = -1

	preambleSeen := 0
	for {
		rec, err := reader.Read()
		if err == io.EOF {
			return nil, nil, nil, contractjson.Invalid(errors.New("CSV header is missing"))
		}
		if err != nil {
			return nil, nil, nil, contractjson.Invalid(fmt.Errorf("CSV header: %w", err))
		}
		if len(rec) > csvMaxColumns {
			return nil, nil, nil, contractjson.Invalid(fmt.Errorf("CSV header exceeds maximum of %d columns", csvMaxColumns))
		}
		nonEmpty := countNonEmptyCSVCells(rec)
		if nonEmpty == 0 {
			continue
		}
		if nonEmpty <= 2 {
			preambleSeen++
			if preambleSeen > brokeragePresetMaxPreambleRecords {
				return nil, nil, nil, contractjson.Invalid(errors.New("CSV preamble exceeded maximum banner lines without finding a brokerage header"))
			}
			continue
		}
		header, headerSet, err := normalizePresetHeader(rec)
		if err != nil {
			return nil, nil, nil, err
		}
		return reader, header, headerSet, nil
	}
}

// DetectBrokerageCSVPreset inspects UTF-8 brokerage CSV headers (skipping leading
// blank lines and institution banner/metadata preamble rows) and returns the single
// unambiguous built-in preset name ("fidelity", "vanguard", or "schwab"), or an
// invalid_input error if 0 or >1 presets match.
func DetectBrokerageCSVPreset(statement string) (string, error) {
	_, _, headerSet, err := scanBrokerageCSVHeader(statement)
	if err != nil {
		return "", err
	}
	spec, err := detectBrokeragePresetFromHeaderSet(headerSet)
	if err != nil {
		return "", err
	}
	return spec.info.Name, nil
}

func validateBrokeragePresetOption(preset string) (brokerageCSVPresetSpec, bool, error) {
	if preset == "auto" {
		return brokerageCSVPresetSpec{}, true, nil
	}
	spec, ok := lookupBrokerageCSVPreset(preset)
	if !ok {
		return brokerageCSVPresetSpec{}, false, contractjson.At("csvPreset", fmt.Errorf("unsupported csvPreset %q: use auto, fidelity, vanguard, or schwab", preset))
	}
	return spec, false, nil
}

func parseSlashUSDate(raw string) (string, error) {
	s := trimASCIIWhitespace(raw)
	parts := strings.Split(s, "/")
	if len(parts) != 3 || len(parts[0]) < 1 || len(parts[0]) > 2 || len(parts[1]) < 1 || len(parts[1]) > 2 || len(parts[2]) != 4 {
		return "", fmt.Errorf("invalid date %q for MM/DD/YYYY", raw)
	}
	for _, p := range parts {
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return "", fmt.Errorf("invalid date %q for MM/DD/YYYY", raw)
			}
		}
	}
	parsed, err := time.Parse("1/2/2006", s)
	if err != nil || parsed.Year() < 1900 || parsed.Year() > 2199 {
		return "", fmt.Errorf("invalid date %q for MM/DD/YYYY", raw)
	}
	return parsed.Format(time.DateOnly), nil
}

func parseISODateStrict(raw string) (string, error) {
	s := trimASCIIWhitespace(raw)
	parsed, err := time.Parse(time.DateOnly, s)
	if err != nil || parsed.Year() < 1900 || parsed.Year() > 2199 {
		return "", fmt.Errorf("invalid date %q for YYYY-MM-DD", raw)
	}
	return parsed.Format(time.DateOnly), nil
}

func parseSchwabDate(raw string) (string, error) {
	s := trimASCIIWhitespace(raw)
	if primary, asOf, ok := strings.Cut(s, " as of "); ok {
		if _, err := parseSlashUSDate(asOf); err != nil {
			return "", fmt.Errorf("invalid Schwab as-of date %q", raw)
		}
		return parseSlashUSDate(primary)
	}
	return parseSlashUSDate(s)
}

func parseVanguardDate(raw string) (string, error) {
	s := trimASCIIWhitespace(raw)
	if strings.ContainsRune(s, '-') {
		return parseISODateStrict(s)
	}
	return parseSlashUSDate(s)
}

func isBlankOrDash(raw string) bool {
	s := trimASCIIWhitespace(raw)
	return s == "" || s == "--"
}

func isNonZeroPresetDollar(raw string) (bool, error) {
	if isBlankOrDash(raw) {
		return false, nil
	}
	amt, err := parseCurrencyCSVAmount(raw, true)
	if err != nil {
		return false, err
	}
	return amt.cents != 0, nil
}

func parsePresetOptionalFee(cells ...string) (USD, error) {
	var total USD
	for _, raw := range cells {
		if isBlankOrDash(raw) {
			continue
		}
		v, err := parseCurrencyCSVAmount(raw, false)
		if err != nil {
			return USD{}, err
		}
		total, err = addMoney(total, v)
		if err != nil {
			return USD{}, err
		}
	}
	return total, nil
}

func indexHeaderMap(header []string) map[string]int {
	idx := make(map[string]int, len(header))
	for i, name := range header {
		idx[name] = i
	}
	return idx
}

func presetCell(rec []string, idx map[string]int, name string) string {
	i, ok := idx[name]
	if !ok || i < 0 || i >= len(rec) {
		return ""
	}
	return trimASCIIWhitespace(rec[i])
}

func presetFirstCell(rec []string, idx map[string]int, names ...string) (string, bool) {
	for _, name := range names {
		if i, ok := idx[name]; ok {
			if i >= 0 && i < len(rec) {
				return trimASCIIWhitespace(rec[i]), true
			}
			return "", true
		}
	}
	return "", false
}

func checkPresetRecordWidth(rec []string, headerLen, line int) error {
	if len(rec) == headerLen {
		return nil
	}
	if len(rec) == headerLen+1 && trimASCIIWhitespace(rec[headerLen]) == "" {
		return nil
	}
	return contractjson.Invalid(fmt.Errorf("CSV line %d: wrong number of fields (got %d, want %d)", line, len(rec), headerLen))
}

func normalizeFidelityAction(raw string) string {
	s := strings.ToLower(strings.Join(strings.Fields(trimASCIIWhitespace(raw)), " "))
	switch {
	case strings.HasPrefix(s, "you bought") || s == "buy" || s == "bought" || s == "purchase":
		return "buy"
	case strings.HasPrefix(s, "you sold") || s == "sell" || s == "sold" || s == "sale":
		return "sell"
	case strings.HasPrefix(s, "dividend received") || s == "dividend" || s == "cash dividend":
		return "dividend"
	case strings.HasPrefix(s, "reinvestment") || s == "drip" || s == "dividend reinvestment" || s == "reinvest dividend":
		return "drip"
	case strings.HasPrefix(s, "interest earned") || strings.HasPrefix(s, "interest received") || s == "interest" || s == "bank interest" || s == "sweep interest":
		return "interest"
	default:
		return ""
	}
}

func normalizeVanguardAction(raw string) string {
	s := strings.ToLower(strings.Join(strings.Fields(trimASCIIWhitespace(raw)), " "))
	switch s {
	case "buy":
		return "buy"
	case "sell":
		return "sell"
	case "dividend", "cash dividend":
		return "dividend"
	case "reinvestment", "dividend reinvestment", "reinvest":
		return "drip"
	case "interest", "sweep interest", "bank interest":
		return "interest"
	default:
		return ""
	}
}

func normalizeSchwabAction(raw string, hasSharesAndPrice bool) (kind string, taxChar string, unsupportedReason string) {
	s := strings.ToLower(strings.Join(strings.Fields(trimASCIIWhitespace(raw)), " "))
	switch s {
	case "buy":
		return "buy", "", ""
	case "sell":
		return "sell", "", ""
	case "cash dividend", "dividend":
		return "dividend", "unknown", ""
	case "qualified dividend":
		return "dividend", "qualified", ""
	case "non-qualified dividend", "nonqualified dividend":
		return "dividend", "ordinary", ""
	case "reinvest shares":
		return "drip", "unknown", ""
	case "reinvest dividend":
		if hasSharesAndPrice {
			return "drip", "unknown", ""
		}
		return "unsupported", "", "Schwab split Reinvest Dividend cash leg without shares and price would double-count dividend income alongside Reinvest Shares; import the Reinvest Shares row or review manually"
	case "bank interest", "credit interest", "interest", "sweep interest":
		return "interest", "", ""
	default:
		return "", "", ""
	}
}

func isFidelityTrailingDisclaimer(rec []string) bool {
	if len(rec) == 0 {
		return false
	}
	first := trimASCIIWhitespace(rec[0])
	if first == "" {
		return false
	}
	if first[0] >= '0' && first[0] <= '9' {
		return false
	}
	for _, cell := range rec[1:] {
		if trimASCIIWhitespace(cell) != "" {
			return false
		}
	}
	return true
}

func isSchwabFooterTotal(rec []string, idx map[string]int) (bool, error) {
	if len(rec) == 0 {
		return false, nil
	}
	if !strings.EqualFold(trimASCIIWhitespace(rec[0]), "Transactions Total") {
		return false, nil
	}
	amountIdx, hasAmount := idx["Amount"]
	for i := 1; i < len(rec); i++ {
		cell := trimASCIIWhitespace(rec[i])
		if cell == "" {
			continue
		}
		if hasAmount && i == amountIdx {
			if _, err := parseCurrencyCSVAmount(cell, true); err != nil {
				return false, err
			}
			continue
		}
		return false, nil
	}
	return true, nil
}

func isVanguardHoldingsHeader(headerSet map[string]bool) bool {
	return headerContainsAll(headerSet, []string{
		"Account Number", "Investment Name", "Symbol", "Shares", "Share Price", "Total Value",
	}) && !headerSet["Trade Date"] && !headerSet["Transaction Type"]
}

func isVanguardTransactionsHeader(headerSet map[string]bool) bool {
	return headerContainsAll(headerSet, []string{
		"Account Number", "Trade Date", "Transaction Type",
		"Symbol", "Shares", "Share Price", "Transaction Description", "Investment Name",
	}) && (headerSet["Net Amount"] || headerSet["Principal Amount"])
}

func buildPresetTradeOrIncomeRow(
	line int,
	dateISO string,
	kind string,
	symbol string,
	sharesRaw string,
	priceRaw string,
	commRaw []string,
	amountRaw string,
	amountIsGrossPrincipal bool,
	taxCharRaw string,
) (parsedBrokerageRow, error) {
	row := parsedBrokerageRow{
		line:   line,
		date:   dateISO,
		kind:   kind,
		symbol: symbol,
	}
	switch kind {
	case "buy":
		if !inventoryLabel(symbol) {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: buy requires an uppercase equity symbol", line))
		}
		shares, err := parseBrokerageCSVShares(sharesRaw, false)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		price, err := parseCurrencyCSVAmount(priceRaw, false)
		if err != nil || price.cents <= 0 {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: buy requires a positive USD price", line))
		}
		comm, err := parsePresetOptionalFee(commRaw...)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: commission/fees: %w", line, err))
		}
		gross, err := shareValue(shares, price)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		totalCost, err := addMoney(gross, comm)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		if !isBlankOrDash(amountRaw) {
			amt, err := parseCurrencyCSVAmount(amountRaw, true)
			if err != nil {
				return row, contractjson.Invalid(fmt.Errorf("CSV line %d: amount: %w", line, err))
			}
			absAmt := amt.cents
			if absAmt < 0 {
				absAmt = -absAmt
			}
			expected := totalCost
			if amountIsGrossPrincipal {
				expected = gross
			}
			if absAmt != expected.cents {
				return row, contractjson.Invalid(fmt.Errorf("CSV line %d: buy amount %s disagrees with expected %s", line, amt, expected))
			}
		}
		row.shares, row.hasShares = shares, true
		row.price, row.hasPrice = price, true
		row.commission, row.hasCommission = comm, true
		row.amount, row.hasAmount = USDFromCents(-totalCost.cents), true

	case "sell":
		if !inventoryLabel(symbol) {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: sell requires an uppercase equity symbol", line))
		}
		shares, err := parseBrokerageCSVShares(sharesRaw, true)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		price, err := parseCurrencyCSVAmount(priceRaw, false)
		if err != nil || price.cents <= 0 {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: sell requires a positive USD price", line))
		}
		comm, err := parsePresetOptionalFee(commRaw...)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: commission/fees: %w", line, err))
		}
		gross, err := shareValue(shares, price)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		netProceeds := USDFromCents(gross.cents - comm.cents)
		if netProceeds.cents < 0 {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: commission exceeds gross sale proceeds", line))
		}
		if !isBlankOrDash(amountRaw) {
			amt, err := parseCurrencyCSVAmount(amountRaw, true)
			if err != nil {
				return row, contractjson.Invalid(fmt.Errorf("CSV line %d: amount: %w", line, err))
			}
			expected := netProceeds
			if amountIsGrossPrincipal {
				expected = gross
			}
			if amt.cents != expected.cents {
				return row, contractjson.Invalid(fmt.Errorf("CSV line %d: sell amount %s disagrees with expected %s", line, amt, expected))
			}
		}
		row.shares, row.hasShares = shares, true
		row.price, row.hasPrice = price, true
		row.commission, row.hasCommission = comm, true
		row.amount, row.hasAmount = netProceeds, true

	case "dividend":
		if !inventoryLabel(symbol) {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: dividend requires an uppercase paying symbol", line))
		}
		if !isBlankOrDash(sharesRaw) {
			if q, err := parseBrokerageCSVShares(sharesRaw, false); err == nil && q.cmp(ShareQuantity{}) > 0 {
				return row, contractjson.Invalid(fmt.Errorf("CSV line %d: dividend row includes positive shares; use drip/reinvestment action", line))
			}
		}
		amt, err := parseCurrencyCSVAmount(amountRaw, true)
		if err != nil || amt.cents <= 0 {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: dividend requires a positive USD amount", line))
		}
		tc, err := normalizeDividendTaxCharacter(taxCharRaw)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		row.amount, row.hasAmount = amt, true
		row.taxCharacter = tc

	case "drip":
		if !inventoryLabel(symbol) {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: drip requires an uppercase paying symbol", line))
		}
		shares, err := parseBrokerageCSVShares(sharesRaw, false)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		price, err := parseCurrencyCSVAmount(priceRaw, false)
		if err != nil || price.cents <= 0 {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: drip requires a positive USD price", line))
		}
		comm, err := parsePresetOptionalFee(commRaw...)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: commission/fees: %w", line, err))
		}
		gross, err := shareValue(shares, price)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		reinvestCost, err := addMoney(gross, comm)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		divAmount := reinvestCost
		if !isBlankOrDash(amountRaw) {
			amt, err := parseCurrencyCSVAmount(amountRaw, true)
			if err != nil || amt.cents == 0 {
				return row, contractjson.Invalid(fmt.Errorf("CSV line %d: drip requires a nonzero USD amount when supplied", line))
			}
			if amt.cents < 0 {
				expected := reinvestCost
				if amountIsGrossPrincipal {
					expected = gross
				}
				if -amt.cents != expected.cents {
					return row, contractjson.Invalid(fmt.Errorf("CSV line %d: drip amount %s disagrees with expected %s", line, amt, expected))
				}
				divAmount = reinvestCost
			} else {
				if amt.cents < reinvestCost.cents {
					return row, contractjson.Invalid(fmt.Errorf("CSV line %d: drip purchase and commission (%s) exceed dividend proceeds (%s)", line, reinvestCost, amt))
				}
				divAmount = amt
			}
		}
		tc, err := normalizeDividendTaxCharacter(taxCharRaw)
		if err != nil {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		row.shares, row.hasShares = shares, true
		row.price, row.hasPrice = price, true
		row.commission, row.hasCommission = comm, true
		row.amount, row.hasAmount = divAmount, true
		row.taxCharacter = tc

	case "interest":
		amt, err := parseCurrencyCSVAmount(amountRaw, true)
		if err != nil || amt.cents <= 0 {
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: interest requires a positive USD amount", line))
		}
		row.symbol = ""
		row.amount, row.hasAmount = amt, true
	}
	return row, nil
}

func parseBrokerageCSVPreset(statement, requestedPreset string) (string, []parsedBrokerageRow, error) {
	spec, isAuto, err := validateBrokeragePresetOption(requestedPreset)
	if err != nil {
		return "", nil, err
	}
	reader, header, headerSet, err := scanBrokerageCSVHeader(statement)
	if err != nil {
		if isAuto {
			return "", nil, contractjson.At("csvPreset", err)
		}
		return "", nil, err
	}
	if isAuto {
		spec, err = detectBrokeragePresetFromHeaderSet(headerSet)
		if err != nil {
			return "", nil, contractjson.At("csvPreset", err)
		}
	}

	switch spec.info.Name {
	case "fidelity":
		for _, req := range spec.info.RequiredHeaders {
			if !headerSet[req] {
				return "", nil, contractjson.Invalid(fmt.Errorf("CSV preset %q requires header %q", spec.info.Name, req))
			}
		}
		rows, err := parseFidelityBrokerageCSV(reader, header)
		return spec.info.Name, rows, err

	case "schwab":
		for _, req := range spec.info.RequiredHeaders {
			if !headerSet[req] {
				return "", nil, contractjson.Invalid(fmt.Errorf("CSV preset %q requires header %q", spec.info.Name, req))
			}
		}
		rows, err := parseSchwabBrokerageCSV(reader, header)
		return spec.info.Name, rows, err

	case "vanguard":
		if !isVanguardHoldingsHeader(headerSet) && !isVanguardTransactionsHeader(headerSet) {
			for _, req := range spec.info.RequiredHeaders {
				if !headerSet[req] {
					return "", nil, contractjson.Invalid(fmt.Errorf("CSV preset %q requires header %q", spec.info.Name, req))
				}
			}
			return "", nil, contractjson.Invalid(errors.New("CSV preset \"vanguard\" requires Net Amount or Principal Amount header"))
		}
		rows, err := parseVanguardBrokerageCSV(reader, header, headerSet)
		return spec.info.Name, rows, err

	default:
		return "", nil, contractjson.At("csvPreset", fmt.Errorf("unsupported csvPreset %q", requestedPreset))
	}
}

// Institution exports can describe one acquisition in both holdings and trades,
// or one distribution as both a dividend and a reinvestment. Keep ambiguous
// rows out of automatic imports, including when one leg was posted earlier.
func flagOverlappingPresetRows(rows []parsedBrokerageRow, history brokerageHistoryIndex) {
	type event struct{ date, symbol, kind string }
	seen := make(map[event]bool)
	for _, lot := range history.openingLots {
		seen[event{lot.Lot.Acquired, lot.Symbol, "opening_lot"}] = true
	}
	for _, execution := range history.executions {
		if trade := execution.Trade; trade.Side == "buy" {
			seen[event{trade.Date, trade.Symbol, "buy"}] = true
		}
	}
	for _, receipt := range history.dividends {
		div := receipt.Dividend
		kind := "dividend"
		if div.Reinvestment != nil {
			kind = "drip"
		}
		seen[event{div.Date, div.Symbol, kind}] = true
	}
	for _, row := range rows {
		if row.unsupportedReason == "" {
			seen[event{row.date, row.symbol, row.kind}] = true
		}
	}
	for i := range rows {
		row := &rows[i]
		if row.unsupportedReason != "" {
			continue
		}
		has := func(kind string) bool { return seen[event{row.date, row.symbol, kind}] }
		switch {
		case (row.kind == "drip" && has("dividend")) || (row.kind == "dividend" && has("drip")):
			row.unsupportedReason = "cash dividend and reinvestment for the same symbol and date require reconciliation to avoid counting dividend income twice"
		case (row.kind == "opening_lot" && (has("buy") || has("drip"))) ||
			((row.kind == "buy" || row.kind == "drip") && has("opening_lot")):
			row.unsupportedReason = "holding and purchase or reinvestment share a symbol and acquisition date; reconcile the lot before importing"
		}
	}
}

func parseFidelityBrokerageCSV(reader *csv.Reader, header []string) ([]parsedBrokerageRow, error) {
	idx := indexHeaderMap(header)
	headerLen := len(header)
	var rows []parsedBrokerageRow
	inFooter := false

	for {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, contractjson.Invalid(fmt.Errorf("CSV: %w", err))
		}
		line, _ := reader.FieldPos(0)
		if len(rec) > csvMaxColumns {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: exceeds maximum of %d columns", line, csvMaxColumns))
		}
		if countNonEmptyCSVCells(rec) == 0 {
			continue
		}
		if isFidelityTrailingDisclaimer(rec) {
			inFooter = true
			continue
		}
		if inFooter {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: unexpected data row after Fidelity trailing disclaimer", line))
		}
		if err := checkPresetRecordWidth(rec, headerLen, line); err != nil {
			return nil, err
		}
		if len(rows) >= csvMaxRows {
			return nil, contractjson.Invalid(fmt.Errorf("CSV exceeds maximum of %d rows", csvMaxRows))
		}

		dateRaw := presetCell(rec, idx, "Run Date")
		if dateRaw == "" {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: missing Run Date", line))
		}
		dateISO, err := parseSlashUSDate(dateRaw)
		if err != nil {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}

		actionRaw := presetCell(rec, idx, "Action")
		if actionRaw == "" {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: missing Action", line))
		}
		symbol := strings.ToUpper(presetCell(rec, idx, "Symbol"))
		desc := presetCell(rec, idx, "Description")
		amountRaw := presetCell(rec, idx, "Amount ($)")

		if exclusion := detectBrokerageExclusion(symbol, actionRaw, desc, "", "", ""); exclusion != "" {
			row := parsedBrokerageRow{
				line:              line,
				date:              dateISO,
				kind:              normalizeFidelityAction(actionRaw),
				symbol:            symbol,
				unsupportedReason: exclusion,
			}
			if row.kind == "" {
				row.kind = "unsupported"
			}
			if !isBlankOrDash(amountRaw) {
				if amt, err := parseCurrencyCSVAmount(amountRaw, true); err == nil {
					row.amount, row.hasAmount = amt, true
				}
			}
			rows = append(rows, row)
			continue
		}

		if accruedRaw := presetCell(rec, idx, "Accrued Interest ($)"); !isBlankOrDash(accruedRaw) {
			nonZero, err := isNonZeroPresetDollar(accruedRaw)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: Accrued Interest ($): %w", line, err))
			}
			if nonZero {
				row := parsedBrokerageRow{
					line:              line,
					date:              dateISO,
					kind:              "unsupported",
					symbol:            symbol,
					unsupportedReason: "bond accrued interest is excluded in v1; v1 supports taxable USD US-equity lots and settled USD cash only",
				}
				if !isBlankOrDash(amountRaw) {
					if amt, err := parseCurrencyCSVAmount(amountRaw, true); err == nil {
						row.amount, row.hasAmount = amt, true
					}
				}
				rows = append(rows, row)
				continue
			}
		}

		kind := normalizeFidelityAction(actionRaw)
		if kind == "" {
			row := parsedBrokerageRow{
				line:              line,
				date:              dateISO,
				kind:              "unsupported",
				symbol:            symbol,
				unsupportedReason: fmt.Sprintf("unsupported Fidelity brokerage action %q in v1", actionRaw),
			}
			if !isBlankOrDash(amountRaw) {
				if amt, err := parseCurrencyCSVAmount(amountRaw, true); err == nil {
					row.amount, row.hasAmount = amt, true
				}
			}
			rows = append(rows, row)
			continue
		}

		row, err := buildPresetTradeOrIncomeRow(
			line,
			dateISO,
			kind,
			symbol,
			presetCell(rec, idx, "Quantity"),
			presetCell(rec, idx, "Price ($)"),
			[]string{presetCell(rec, idx, "Commission ($)"), presetCell(rec, idx, "Fees ($)")},
			amountRaw,
			false,
			"",
		)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, contractjson.Invalid(errors.New("CSV requires at least one brokerage statement row"))
	}
	return rows, nil
}

func parseSchwabBrokerageCSV(reader *csv.Reader, header []string) ([]parsedBrokerageRow, error) {
	idx := indexHeaderMap(header)
	headerLen := len(header)
	var rows []parsedBrokerageRow
	inFooter := false

	for {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, contractjson.Invalid(fmt.Errorf("CSV: %w", err))
		}
		line, _ := reader.FieldPos(0)
		if len(rec) > csvMaxColumns {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: exceeds maximum of %d columns", line, csvMaxColumns))
		}
		if countNonEmptyCSVCells(rec) == 0 {
			continue
		}
		isFooter, footerErr := isSchwabFooterTotal(rec, idx)
		if footerErr != nil {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: invalid Transactions Total footer: %w", line, footerErr))
		}
		if isFooter {
			inFooter = true
			continue
		}
		if inFooter {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: unexpected data row after Schwab Transactions Total footer", line))
		}
		if err := checkPresetRecordWidth(rec, headerLen, line); err != nil {
			return nil, err
		}
		if len(rows) >= csvMaxRows {
			return nil, contractjson.Invalid(fmt.Errorf("CSV exceeds maximum of %d rows", csvMaxRows))
		}

		dateRaw := presetCell(rec, idx, "Date")
		if dateRaw == "" {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: missing Date", line))
		}
		dateISO, err := parseSchwabDate(dateRaw)
		if err != nil {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}

		actionRaw := presetCell(rec, idx, "Action")
		if actionRaw == "" {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: missing Action", line))
		}
		symbol := strings.ToUpper(presetCell(rec, idx, "Symbol"))
		desc := presetCell(rec, idx, "Description")
		sharesRaw := presetCell(rec, idx, "Quantity")
		priceRaw := presetCell(rec, idx, "Price")
		amountRaw := presetCell(rec, idx, "Amount")

		if exclusion := detectBrokerageExclusion(symbol, actionRaw, desc, "", "", ""); exclusion != "" {
			k, _, _ := normalizeSchwabAction(actionRaw, !isBlankOrDash(sharesRaw) && !isBlankOrDash(priceRaw))
			if k == "" {
				k = "unsupported"
			}
			row := parsedBrokerageRow{
				line:              line,
				date:              dateISO,
				kind:              k,
				symbol:            symbol,
				unsupportedReason: exclusion,
			}
			if !isBlankOrDash(amountRaw) {
				if amt, err := parseCurrencyCSVAmount(amountRaw, true); err == nil {
					row.amount, row.hasAmount = amt, true
				}
			}
			rows = append(rows, row)
			continue
		}

		kind, taxChar, actionUnsupported := normalizeSchwabAction(actionRaw, !isBlankOrDash(sharesRaw) && !isBlankOrDash(priceRaw))
		if actionUnsupported != "" || kind == "" || kind == "unsupported" {
			reason := actionUnsupported
			if reason == "" {
				reason = fmt.Sprintf("unsupported Schwab brokerage action %q in v1", actionRaw)
			}
			row := parsedBrokerageRow{
				line:              line,
				date:              dateISO,
				kind:              "unsupported",
				symbol:            symbol,
				unsupportedReason: reason,
			}
			if !isBlankOrDash(amountRaw) {
				if amt, err := parseCurrencyCSVAmount(amountRaw, true); err == nil {
					row.amount, row.hasAmount = amt, true
				}
			}
			rows = append(rows, row)
			continue
		}

		row, err := buildPresetTradeOrIncomeRow(
			line,
			dateISO,
			kind,
			symbol,
			sharesRaw,
			priceRaw,
			[]string{presetCell(rec, idx, "Fees & Comm")},
			amountRaw,
			false,
			taxChar,
		)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, contractjson.Invalid(errors.New("CSV requires at least one brokerage statement row"))
	}
	return rows, nil
}

func parseVanguardBrokerageCSV(reader *csv.Reader, firstHeader []string, firstSet map[string]bool) ([]parsedBrokerageRow, error) {
	section := "transactions"
	if isVanguardHoldingsHeader(firstSet) {
		section = "holdings"
	}
	idx := indexHeaderMap(firstHeader)
	headerLen := len(firstHeader)
	seenTransactions := section == "transactions"
	var sourceAccount string
	var rows []parsedBrokerageRow

	for {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, contractjson.Invalid(fmt.Errorf("CSV: %w", err))
		}
		line, _ := reader.FieldPos(0)
		if len(rec) > csvMaxColumns {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: exceeds maximum of %d columns", line, csvMaxColumns))
		}
		if countNonEmptyCSVCells(rec) == 0 {
			continue
		}

		// Transition cleanly from Vanguard Holdings section to Transactions section.
		if section == "holdings" && !seenTransactions && countNonEmptyCSVCells(rec) >= 6 {
			if nextHeader, nextSet, herr := normalizePresetHeader(rec); herr == nil && isVanguardTransactionsHeader(nextSet) {
				section = "transactions"
				seenTransactions = true
				idx = indexHeaderMap(nextHeader)
				headerLen = len(nextHeader)
				continue
			}
		}

		if err := checkPresetRecordWidth(rec, headerLen, line); err != nil {
			return nil, err
		}
		if len(rows) >= csvMaxRows {
			return nil, contractjson.Invalid(fmt.Errorf("CSV exceeds maximum of %d rows", csvMaxRows))
		}

		account := presetCell(rec, idx, "Account Number")
		if account == "" || (sourceAccount != "" && account != sourceAccount) {
			return nil, contractjson.At("statement", fmt.Errorf("CSV line %d: Vanguard rows must identify a single source account across all sections", line))
		}
		sourceAccount = account

		if section == "holdings" {
			row, err := parseVanguardHoldingRow(rec, idx, line)
			if err != nil {
				return nil, err
			}
			rows = append(rows, row)
			continue
		}

		row, err := parseVanguardTransactionRow(rec, idx, line)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, contractjson.Invalid(errors.New("CSV requires at least one brokerage statement row"))
	}
	return rows, nil
}

func parseVanguardHoldingRow(rec []string, idx map[string]int, line int) (parsedBrokerageRow, error) {
	symbol := strings.ToUpper(presetCell(rec, idx, "Symbol"))
	invName := presetCell(rec, idx, "Investment Name")
	sharesRaw := presetCell(rec, idx, "Shares")
	priceRaw := presetCell(rec, idx, "Share Price")
	totalValRaw := presetCell(rec, idx, "Total Value")
	costBasisRaw, _ := presetFirstCell(rec, idx, "Cost Basis", "Total Cost", "Basis")
	acqDateRaw, _ := presetFirstCell(rec, idx, "Acquisition Date", "Acquired Date", "Purchase Date")
	acqTypeRaw := presetCell(rec, idx, "Acquisition Type")
	washRaw := presetCell(rec, idx, "Wash Sale")
	basisMethodRaw := presetCell(rec, idx, "Basis Method")

	var dateISO string
	if !isBlankOrDash(acqDateRaw) {
		parsed, err := parseVanguardDate(acqDateRaw)
		if err != nil {
			return parsedBrokerageRow{}, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
		}
		dateISO = parsed
	}

	if exclusion := detectBrokerageExclusion(symbol, "opening_lot", invName, washRaw, basisMethodRaw, ""); exclusion != "" {
		row := parsedBrokerageRow{
			line:              line,
			date:              dateISO,
			kind:              "unsupported",
			symbol:            symbol,
			unsupportedReason: exclusion,
		}
		if !isBlankOrDash(totalValRaw) {
			if amt, err := parseCurrencyCSVAmount(totalValRaw, true); err == nil {
				row.amount, row.hasAmount = amt, true
			}
		}
		return row, nil
	}

	if !inventoryLabel(symbol) {
		return parsedBrokerageRow{}, contractjson.Invalid(fmt.Errorf("CSV line %d: Vanguard Holdings row requires an uppercase equity symbol", line))
	}
	shares, err := parseBrokerageCSVShares(sharesRaw, false)
	if err != nil {
		return parsedBrokerageRow{}, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
	}
	var price USD
	hasPrice := false
	if !isBlankOrDash(priceRaw) {
		p, err := parseCurrencyCSVAmount(priceRaw, false)
		if err != nil || p.cents <= 0 {
			return parsedBrokerageRow{}, contractjson.Invalid(fmt.Errorf("CSV line %d: Vanguard Holdings row requires a positive USD Share Price", line))
		}
		price, hasPrice = p, true
	}
	var totalVal USD
	hasTotalVal := false
	if !isBlankOrDash(totalValRaw) {
		tv, err := parseCurrencyCSVAmount(totalValRaw, false)
		if err != nil {
			return parsedBrokerageRow{}, contractjson.Invalid(fmt.Errorf("CSV line %d: Total Value: %w", line, err))
		}
		totalVal, hasTotalVal = tv, true
	}

	row := parsedBrokerageRow{
		line:      line,
		date:      dateISO,
		symbol:    symbol,
		shares:    shares,
		hasShares: true,
		price:     price,
		hasPrice:  hasPrice,
	}
	switch {
	case dateISO == "":
		row.unsupportedReason = "Vanguard Holdings row lacks the Acquisition Date required for an opening tax lot"
	case isBlankOrDash(costBasisRaw):
		row.unsupportedReason = "Vanguard Holdings row lacks the Cost Basis required for an opening tax lot"
	case !hasPrice && !hasTotalVal:
		row.unsupportedReason = "Vanguard Holdings row requires Total Value or Share Price to value an opening tax lot"
	}
	if row.unsupportedReason != "" {
		row.kind = "unsupported"
		row.amount, row.hasAmount = totalVal, hasTotalVal
		return row, nil
	}

	basis, err := parseCurrencyCSVAmount(costBasisRaw, false)
	if err != nil {
		return row, contractjson.Invalid(fmt.Errorf("CSV line %d: Cost Basis: %w", line, err))
	}
	row.kind = "opening_lot"
	if hasTotalVal {
		row.marketValue = &totalVal
	}
	row.costBasis, row.hasCostBasis = basis, true
	row.amount, row.hasAmount = basis, true
	row.hasCommission = true

	if acqLower := strings.ToLower(acqTypeRaw); acqLower != "" {
		switch BrokerageAcquisitionType(acqLower) {
		case BrokeragePurchase, BrokerageInherited:
			row.acquisitionType = BrokerageAcquisitionType(acqLower)
		default:
			return row, contractjson.Invalid(fmt.Errorf("CSV line %d: Acquisition Type must be purchase or inherited", line))
		}
	}
	return row, nil
}

func parseVanguardTransactionRow(rec []string, idx map[string]int, line int) (parsedBrokerageRow, error) {
	dateRaw := presetCell(rec, idx, "Trade Date")
	if dateRaw == "" {
		return parsedBrokerageRow{}, contractjson.Invalid(fmt.Errorf("CSV line %d: missing Trade Date", line))
	}
	dateISO, err := parseVanguardDate(dateRaw)
	if err != nil {
		return parsedBrokerageRow{}, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
	}

	actionRaw := presetCell(rec, idx, "Transaction Type")
	if actionRaw == "" {
		return parsedBrokerageRow{}, contractjson.Invalid(fmt.Errorf("CSV line %d: missing Transaction Type", line))
	}
	symbol := strings.ToUpper(presetCell(rec, idx, "Symbol"))
	desc := strings.TrimSpace(presetCell(rec, idx, "Transaction Description") + " " + presetCell(rec, idx, "Investment Name"))
	washRaw := presetCell(rec, idx, "Wash Sale")
	basisMethodRaw := presetCell(rec, idx, "Basis Method")

	netAmountRaw, hasNetCol := presetFirstCell(rec, idx, "Net Amount")
	principalRaw, _ := presetFirstCell(rec, idx, "Principal Amount")
	amountRaw := netAmountRaw
	amountIsGrossPrincipal := false
	if !hasNetCol || isBlankOrDash(amountRaw) {
		amountRaw = principalRaw
		amountIsGrossPrincipal = !isBlankOrDash(principalRaw)
	}

	if exclusion := detectBrokerageExclusion(symbol, actionRaw, desc, washRaw, basisMethodRaw, ""); exclusion != "" {
		row := parsedBrokerageRow{
			line:              line,
			date:              dateISO,
			kind:              normalizeVanguardAction(actionRaw),
			symbol:            symbol,
			unsupportedReason: exclusion,
		}
		if row.kind == "" {
			row.kind = "unsupported"
		}
		if !isBlankOrDash(amountRaw) {
			if amt, err := parseCurrencyCSVAmount(amountRaw, true); err == nil {
				row.amount, row.hasAmount = amt, true
			}
		}
		return row, nil
	}

	if accruedRaw := presetCell(rec, idx, "Accrued Interest"); !isBlankOrDash(accruedRaw) {
		nonZero, err := isNonZeroPresetDollar(accruedRaw)
		if err != nil {
			return parsedBrokerageRow{}, contractjson.Invalid(fmt.Errorf("CSV line %d: Accrued Interest: %w", line, err))
		}
		if nonZero {
			row := parsedBrokerageRow{
				line:              line,
				date:              dateISO,
				kind:              "unsupported",
				symbol:            symbol,
				unsupportedReason: "bond accrued interest is excluded in v1; v1 supports taxable USD US-equity lots and settled USD cash only",
			}
			if !isBlankOrDash(amountRaw) {
				if amt, err := parseCurrencyCSVAmount(amountRaw, true); err == nil {
					row.amount, row.hasAmount = amt, true
				}
			}
			return row, nil
		}
	}

	kind := normalizeVanguardAction(actionRaw)
	if kind == "" {
		row := parsedBrokerageRow{
			line:              line,
			date:              dateISO,
			kind:              "unsupported",
			symbol:            symbol,
			unsupportedReason: fmt.Sprintf("unsupported Vanguard brokerage action %q in v1", actionRaw),
		}
		if !isBlankOrDash(amountRaw) {
			if amt, err := parseCurrencyCSVAmount(amountRaw, true); err == nil {
				row.amount, row.hasAmount = amt, true
			}
		}
		return row, nil
	}

	commRaw, _ := presetFirstCell(rec, idx, "Commission Fees", "Commissions and Fees")
	return buildPresetTradeOrIncomeRow(
		line,
		dateISO,
		kind,
		symbol,
		presetCell(rec, idx, "Shares"),
		presetCell(rec, idx, "Share Price"),
		[]string{commRaw},
		amountRaw,
		amountIsGrossPrincipal,
		"",
	)
}
