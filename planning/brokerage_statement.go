package planning

import (
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const brokerageCSVRefKind = "brokerage-csv-ref"

// BrokerageStatementRequest previews or atomically imports a taxable USD
// brokerage statement into a saved itemized brokerage account.
type BrokerageStatementRequest struct {
	Account         string                             `json:"account"`
	Revision        Revision                           `json:"revision"`
	Statement       string                             `json:"statement"`
	CSVMapping      *BrokerageCSVMapping               `json:"csvMapping,omitempty"`
	CSVPreset       string                             `json:"csvPreset,omitempty"`
	SecurityAliases map[string]string                  `json:"securityAliases,omitempty"`
	LotReliefPolicy string                             `json:"lotReliefPolicy,omitempty"`
	LotSelections   map[string][]BrokerageLotSelection `json:"lotSelections,omitempty"`
	RowReferences   map[string]CSVReferenceChoice      `json:"rowReferences,omitempty"`
	StandingAuth    *StandingAuthContext               `json:"standingAuth,omitempty"`
}

func (q *BrokerageStatementRequest) UnmarshalJSON(raw []byte) error {
	type wire BrokerageStatementRequest
	return contractjson.Object(raw, (*wire)(q))
}

// BrokerageCSVMapping identifies columns of a comma-delimited USD taxable
// brokerage activity CSV. Reuses the strict US currency amount parser and CSV
// DoS bounds from bank-csv-presets.
type BrokerageCSVMapping struct {
	Currency              string `json:"currency"`
	DateFormat            string `json:"dateFormat"`
	DateColumn            string `json:"dateColumn"`
	ActionColumn          string `json:"actionColumn"`
	SymbolColumn          string `json:"symbolColumn,omitempty"`
	DescriptionColumn     string `json:"descriptionColumn,omitempty"`
	ReferenceColumn       string `json:"referenceColumn,omitempty"`
	ReferencePolicy       string `json:"referencePolicy,omitempty"`
	SharesColumn          string `json:"sharesColumn,omitempty"`
	PriceColumn           string `json:"priceColumn,omitempty"`
	CommissionColumn      string `json:"commissionColumn,omitempty"`
	FeesColumn            string `json:"feesColumn,omitempty"`
	AmountColumn          string `json:"amountColumn,omitempty"`
	CostBasisColumn       string `json:"costBasisColumn,omitempty"`
	TaxCharacterColumn    string `json:"taxCharacterColumn,omitempty"`
	AcquisitionTypeColumn string `json:"acquisitionTypeColumn,omitempty"`
	AmountFormat          string `json:"amountFormat,omitempty"`
	WashSaleColumn        string `json:"washSaleColumn,omitempty"`
	BasisMethodColumn     string `json:"basisMethodColumn,omitempty"`
}

func (m *BrokerageCSVMapping) UnmarshalJSON(raw []byte) error {
	type wire BrokerageCSVMapping
	return contractjson.Object(raw, (*wire)(m))
}

// BrokerageLotSelection identifies one open tax lot and exact share quantity
// to relieve on a brokerage sale under IRC section 1012 specific identification.
type BrokerageLotSelection struct {
	LotID  string        `json:"lotId"`
	Shares ShareQuantity `json:"shares"`
}

func (s *BrokerageLotSelection) UnmarshalJSON(raw []byte) error {
	type wire BrokerageLotSelection
	return contractjson.Object(raw, (*wire)(s))
}

// BrokerageLotRelief records one relieved lot leg for a brokerage sale,
// including exact-cent allocated basis, realized gain, and holding term.
type BrokerageLotRelief struct {
	LotID           string                   `json:"lotId"`
	Shares          ShareQuantity            `json:"shares"`
	Acquired        string                   `json:"acquired"`
	Term            string                   `json:"term"`
	AcquisitionType BrokerageAcquisitionType `json:"acquisitionType,omitempty"`
	AllocatedBasis  USD                      `json:"allocatedBasis"`
	RealizedGain    USD                      `json:"realizedGain"`
}

// BrokerageStatementRow describes one parsed brokerage statement row, its
// identity and tax-lot relief status, and any conflict or exclusion reason.
type BrokerageStatementRow struct {
	CSVLine         int                  `json:"csvLine,omitempty"`
	ActivityID      string               `json:"activityId"`
	Date            string               `json:"date,omitempty"`
	Kind            string               `json:"kind"`
	Symbol          string               `json:"symbol,omitempty"`
	Shares          *ShareQuantity       `json:"shares,omitempty"`
	Price           *USD                 `json:"price,omitempty"`
	Commission      *USD                 `json:"commission,omitempty"`
	Amount          *USD                 `json:"amount,omitempty"`
	LotRelief       []BrokerageLotRelief `json:"lotRelief,omitempty"`
	ReferenceReview *CSVReferenceReview  `json:"referenceReview,omitempty"`
	Status          string               `json:"status"`
	Reason          string               `json:"reason,omitempty"`
}

// BrokerageStatementResult summarizes a brokerage statement preview or atomic
// batch import, including readiness and applied/duplicate row counts.
type BrokerageStatementResult struct {
	Account                string                            `json:"account"`
	Revision               Revision                          `json:"revision"`
	CSVPreset              string                            `json:"csvPreset,omitempty"`
	Ready                  bool                              `json:"ready"`
	Rows                   []BrokerageStatementRow           `json:"rows"`
	PositionReconciliation []BrokeragePositionReconciliation `json:"positionReconciliation,omitempty"`
	AppliedCount           int                               `json:"appliedCount"`
	DuplicateCount         int                               `json:"duplicateCount"`
}

type parsedBrokerageRow struct {
	line              int
	id                string
	date              string
	kind              string
	symbol            string
	shares            ShareQuantity
	hasShares         bool
	price             USD
	hasPrice          bool
	commission        USD
	hasCommission     bool
	amount            USD
	hasAmount         bool
	costBasis         USD
	hasCostBasis      bool
	marketValue       *USD
	taxCharacter      string
	acquisitionType   BrokerageAcquisitionType
	unsupportedReason string
}

type brokerageCSVColumns struct {
	date, action, symbol, description, reference int
	shares, price, commission, fees, amount      int
	costBasis, taxCharacter, acquisitionType     int
	washSale, basisMethod                        int
	dateLayout                                   string
	amountFormat                                 string
}

func (m BrokerageCSVMapping) resolve(header []string) (brokerageCSVColumns, error) {
	c := brokerageCSVColumns{
		date: -1, action: -1, symbol: -1, description: -1, reference: -1,
		shares: -1, price: -1, commission: -1, fees: -1, amount: -1,
		costBasis: -1, taxCharacter: -1, acquisitionType: -1,
		washSale: -1, basisMethod: -1,
	}
	if m.Currency != "USD" {
		return c, contractjson.At("csvMapping", contractjson.At("currency", errors.New("csvMapping.currency must explicitly be USD")))
	}
	c.dateLayout = map[string]string{"YYYY-MM-DD": time.DateOnly, "MM/DD/YYYY": "01/02/2006", "DD/MM/YYYY": "02/01/2006"}[m.DateFormat]
	if c.dateLayout == "" {
		return c, contractjson.At("csvMapping", contractjson.At("dateFormat", errors.New("csvMapping.dateFormat must be YYYY-MM-DD, MM/DD/YYYY or DD/MM/YYYY")))
	}
	if strings.TrimSpace(m.DateColumn) == "" {
		return c, contractjson.At("csvMapping", contractjson.At("dateColumn", errors.New("csvMapping.dateColumn is required")))
	}
	if strings.TrimSpace(m.ActionColumn) == "" {
		return c, contractjson.At("csvMapping", contractjson.At("actionColumn", errors.New("csvMapping.actionColumn is required")))
	}
	if m.ReferencePolicy != "" && m.ReferencePolicy != "review_missing" {
		return c, contractjson.At("csvMapping", contractjson.At("referencePolicy", errors.New("csvMapping.referencePolicy must be review_missing when supplied")))
	}
	if m.ReferenceColumn == "" && m.ReferencePolicy == "" {
		return c, contractjson.At("csvMapping", contractjson.At("referenceColumn", errors.New("csvMapping.referenceColumn is required: supply a stable reference per activity or set referencePolicy to review_missing")))
	}
	if m.AmountFormat != "" && m.AmountFormat != "plain" && m.AmountFormat != "currency" {
		return c, contractjson.At("csvMapping", contractjson.At("amountFormat", errors.New("csvMapping.amountFormat must be plain or currency when supplied")))
	}
	c.amountFormat = m.AmountFormat

	byName := make(map[string]int, len(header))
	for i, name := range header {
		if _, exists := byName[name]; exists || strings.TrimSpace(name) == "" {
			return c, contractjson.Invalid(fmt.Errorf("CSV header column %d is empty or duplicated: %q", i+1, name))
		}
		byName[name] = i
	}
	type colBind struct {
		name  string
		index *int
		req   bool
	}
	bindings := []colBind{
		{m.DateColumn, &c.date, true},
		{m.ActionColumn, &c.action, true},
		{m.SymbolColumn, &c.symbol, false},
		{m.DescriptionColumn, &c.description, false},
		{m.ReferenceColumn, &c.reference, false},
		{m.SharesColumn, &c.shares, false},
		{m.PriceColumn, &c.price, false},
		{m.CommissionColumn, &c.commission, false},
		{m.FeesColumn, &c.fees, false},
		{m.AmountColumn, &c.amount, false},
		{m.CostBasisColumn, &c.costBasis, false},
		{m.TaxCharacterColumn, &c.taxCharacter, false},
		{m.AcquisitionTypeColumn, &c.acquisitionType, false},
		{m.WashSaleColumn, &c.washSale, false},
		{m.BasisMethodColumn, &c.basisMethod, false},
	}
	for _, b := range bindings {
		if b.name == "" && !b.req {
			continue
		}
		i, ok := byName[b.name]
		if !ok {
			return c, contractjson.At("csvMapping", fmt.Errorf("CSV mapping header %q is missing or mapped more than once", b.name))
		}
		*b.index = i
		delete(byName, b.name)
	}
	return c, nil
}

func (c brokerageCSVColumns) cell(rec []string, idx int) string {
	if idx < 0 || idx >= len(rec) {
		return ""
	}
	return strings.TrimSpace(rec[idx])
}

func (c brokerageCSVColumns) parseDollar(raw string, signed bool) (USD, error) {
	if c.amountFormat == "currency" {
		return parseCurrencyCSVAmount(raw, signed)
	}
	return csvDollar(raw, signed)
}

func parseBrokerageCSVShares(raw string, allowNegative bool) (ShareQuantity, error) {
	s := trimASCIIWhitespace(raw)
	if s == "" {
		return ShareQuantity{}, errors.New("missing share quantity")
	}
	if strings.HasPrefix(s, "+") {
		s = s[1:]
		if strings.HasPrefix(s, "-") {
			return ShareQuantity{}, errors.New("invalid share quantity sign")
		}
	} else if strings.HasPrefix(s, "-") {
		if !allowNegative {
			return ShareQuantity{}, errors.New("share quantity must be positive")
		}
		s = s[1:]
	}
	if strings.ContainsRune(s, ',') {
		intPart, fracPart, hasDot := strings.Cut(s, ".")
		groups := strings.Split(intPart, ",")
		if len(groups) < 2 || len(groups[0]) < 1 || len(groups[0]) > 3 || groups[0][0] < '1' || groups[0][0] > '9' {
			return ShareQuantity{}, errors.New("invalid comma grouping in share quantity")
		}
		for _, g := range groups[1:] {
			if len(g) != 3 {
				return ShareQuantity{}, errors.New("invalid comma grouping in share quantity")
			}
		}
		s = strings.ReplaceAll(intPart, ",", "")
		if hasDot {
			s += "." + fracPart
		}
	}
	q, err := ParseShareQuantity(s)
	if err != nil {
		return ShareQuantity{}, err
	}
	if q.cmp(ShareQuantity{}) <= 0 {
		return ShareQuantity{}, errors.New("supply positive shares")
	}
	return q, nil
}

var moneyMarketSweepSymbols = map[string]bool{
	"SPAXX": true,
	"VMFXX": true,
	"SWVXX": true,
}

func detectBrokerageExclusion(symbol, action, desc, washRaw, basisRaw, taxCharRaw string) string {
	symUpper := strings.ToUpper(strings.TrimSpace(symbol))
	actionLower := strings.ToLower(strings.TrimSpace(action))
	descLower := strings.ToLower(strings.TrimSpace(desc))
	washLower := strings.ToLower(strings.TrimSpace(washRaw))
	basisLower := strings.ToLower(strings.TrimSpace(basisRaw))
	taxLower := strings.ToLower(strings.TrimSpace(taxCharRaw))

	symClean := strings.TrimRight(symUpper, "*")
	if moneyMarketSweepSymbols[symUpper] || moneyMarketSweepSymbols[symClean] ||
		strings.Contains(descLower, "spaxx") || strings.Contains(descLower, "vmfxx") || strings.Contains(descLower, "swvxx") ||
		strings.Contains(actionLower, "spaxx") || strings.Contains(actionLower, "vmfxx") || strings.Contains(actionLower, "swvxx") {
		return "money-market sweep fund (SPAXX/VMFXX/SWVXX) is excluded in v1; v1 supports taxable USD US-equity lots and settled USD cash only"
	}
	if basisLower != "" && (strings.Contains(basisLower, "average") || strings.Contains(basisLower, "avg")) ||
		strings.Contains(actionLower, "average cost") || strings.Contains(actionLower, "avg cost") ||
		strings.Contains(descLower, "average cost") || strings.Contains(descLower, "avg cost") {
		return "mutual fund average-cost basis (Treas. Reg. §1.1012-1(e)) is not supported; use specific lot cost basis"
	}
	if washLower != "" && washLower != "false" && washLower != "no" && washLower != "n" && washLower != "none" &&
		washLower != "0" && washLower != "0.0" && washLower != "0.00" && washLower != "$0" && washLower != "$0.00" ||
		strings.Contains(actionLower, "wash sale") || strings.Contains(actionLower, "wash-sale") ||
		strings.Contains(descLower, "wash sale") || strings.Contains(descLower, "wash-sale") {
		return "wash-sale basis adjustment (IRC §1091) is not supported in batch statement import; adjust lot basis separately"
	}
	if taxLower == "return_of_capital" || taxLower == "return of capital" || taxLower == "roc" ||
		strings.Contains(actionLower, "return of capital") || strings.Contains(descLower, "return of capital") {
		return "return of capital requires a separate basis adjustment and cannot be imported as dividend income"
	}
	return ""
}

func normalizeBrokerageAction(raw string) string {
	s := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(raw)), " "))
	switch s {
	case "opening_lot", "opening-lot", "opening lot", "opening":
		return "opening_lot"
	case "buy", "bought", "purchase", "you bought":
		return "buy"
	case "sell", "sold", "sale", "you sold":
		return "sell"
	case "dividend", "cash dividend", "cash_dividend", "div", "dividend received":
		return "dividend"
	case "drip", "reinvest", "reinvestment", "dividend reinvestment", "reinvest dividend":
		return "drip"
	case "interest", "sweep interest", "bank interest", "interest earned", "interest received":
		return "interest"
	default:
		return ""
	}
}

func parseBrokerageCSV(statement string, mapping BrokerageCSVMapping) ([]parsedBrokerageRow, error) {
	if len(statement) > csvMaxBytes {
		return nil, contractjson.Invalid(errors.New("statement exceeds 4 MiB"))
	}
	if !utf8.ValidString(statement) || strings.ContainsRune(statement, 0) {
		return nil, contractjson.Invalid(errors.New("CSV must contain UTF-8 text without NUL characters"))
	}
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(statement, "\uFEFF")))
	header, err := reader.Read()
	if err != nil {
		return nil, contractjson.Invalid(fmt.Errorf("CSV header: %w", err))
	}
	if len(header) > csvMaxColumns {
		return nil, contractjson.Invalid(fmt.Errorf("CSV header exceeds maximum of %d columns", csvMaxColumns))
	}
	cols, err := mapping.resolve(header)
	if err != nil {
		return nil, err
	}

	var rows []parsedBrokerageRow
	seenIDs := map[string]int{}
	for {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, contractjson.Invalid(fmt.Errorf("CSV: %w", err))
		}
		line, _ := reader.FieldPos(0)
		if len(rows) >= csvMaxRows {
			return nil, contractjson.Invalid(fmt.Errorf("CSV exceeds maximum of %d rows", csvMaxRows))
		}

		id := cols.cell(rec, cols.reference)
		if id != "" {
			if !inventoryLabel(id) {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: invalid reference %q", line, id))
			}
			if first, dup := seenIDs[id]; dup {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: reference %q also appears on line %d; resolve the duplicate before importing", line, id, first))
			}
			seenIDs[id] = line
		}

		dateRaw := cols.cell(rec, cols.date)
		if dateRaw == "" {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: missing activity date", line))
		}
		parsedDate, err := time.Parse(cols.dateLayout, dateRaw)
		if err != nil || parsedDate.Year() < 1900 || parsedDate.Year() > 2199 {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: invalid date %q for %s", line, dateRaw, mapping.DateFormat))
		}
		dateISO := parsedDate.Format(time.DateOnly)

		actionRaw := cols.cell(rec, cols.action)
		if actionRaw == "" {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: missing action", line))
		}
		symbol := strings.ToUpper(cols.cell(rec, cols.symbol))
		desc := cols.cell(rec, cols.description)
		washRaw := cols.cell(rec, cols.washSale)
		basisMethodRaw := cols.cell(rec, cols.basisMethod)
		taxCharRaw := cols.cell(rec, cols.taxCharacter)

		row := parsedBrokerageRow{
			line:   line,
			id:     id,
			date:   dateISO,
			symbol: symbol,
		}

		if exclusion := detectBrokerageExclusion(symbol, actionRaw, desc, washRaw, basisMethodRaw, taxCharRaw); exclusion != "" {
			row.kind = normalizeBrokerageAction(actionRaw)
			if row.kind == "" {
				row.kind = "unsupported"
			}
			row.unsupportedReason = exclusion
			if rawAmt := cols.cell(rec, cols.amount); rawAmt != "" {
				if amt, err := cols.parseDollar(rawAmt, true); err == nil {
					row.amount = amt
					row.hasAmount = true
				}
			}
			rows = append(rows, row)
			continue
		}

		kind := normalizeBrokerageAction(actionRaw)
		if kind == "" {
			row.kind = "unsupported"
			row.unsupportedReason = fmt.Sprintf("unsupported brokerage action %q in v1", actionRaw)
			if rawAmt := cols.cell(rec, cols.amount); rawAmt != "" {
				if amt, err := cols.parseDollar(rawAmt, true); err == nil {
					row.amount = amt
					row.hasAmount = true
				}
			}
			rows = append(rows, row)
			continue
		}
		row.kind = kind

		if id == "" && mapping.ReferencePolicy != "review_missing" {
			return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: missing stable reference; supply the same ID on every export or set referencePolicy to review_missing", line))
		}

		parseOptionalFee := func() (USD, error) {
			var total USD
			if raw := cols.cell(rec, cols.commission); raw != "" {
				v, err := cols.parseDollar(raw, false)
				if err != nil {
					return USD{}, fmt.Errorf("commission: %w", err)
				}
				total = v
			}
			if raw := cols.cell(rec, cols.fees); raw != "" {
				v, err := cols.parseDollar(raw, false)
				if err != nil {
					return USD{}, fmt.Errorf("fees: %w", err)
				}
				total, err = addMoney(total, v)
				if err != nil {
					return USD{}, err
				}
			}
			return total, nil
		}

		switch kind {
		case "opening_lot":
			if !inventoryLabel(symbol) {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: opening_lot requires an uppercase equity symbol", line))
			}
			shares, err := parseBrokerageCSVShares(cols.cell(rec, cols.shares), false)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			row.shares, row.hasShares = shares, true
			comm, err := parseOptionalFee()
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			row.commission, row.hasCommission = comm, true
			if rawPrice := cols.cell(rec, cols.price); rawPrice != "" {
				p, err := cols.parseDollar(rawPrice, false)
				if err != nil || p.cents <= 0 {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: opening_lot requires a positive USD price when supplied", line))
				}
				row.price, row.hasPrice = p, true
			}
			switch {
			case cols.cell(rec, cols.costBasis) != "":
				cb, err := cols.parseDollar(cols.cell(rec, cols.costBasis), false)
				if err != nil {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: costBasis: %w", line, err))
				}
				row.costBasis, row.hasCostBasis = cb, true
			case cols.cell(rec, cols.amount) != "":
				amt, err := cols.parseDollar(cols.cell(rec, cols.amount), true)
				if err != nil {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: amount: %w", line, err))
				}
				if amt.cents < 0 {
					amt = USDFromCents(-amt.cents)
				}
				row.costBasis, row.hasCostBasis = amt, true
			case row.hasPrice:
				gross, err := shareValue(shares, row.price)
				if err != nil {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
				}
				cb, err := addMoney(gross, comm)
				if err != nil {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
				}
				row.costBasis, row.hasCostBasis = cb, true
			default:
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: opening_lot requires costBasis, amount, or price", line))
			}
			row.amount, row.hasAmount = row.costBasis, true
			if acqRaw := strings.ToLower(cols.cell(rec, cols.acquisitionType)); acqRaw != "" {
				switch BrokerageAcquisitionType(acqRaw) {
				case BrokeragePurchase, BrokerageInherited:
					row.acquisitionType = BrokerageAcquisitionType(acqRaw)
				default:
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: acquisitionType must be purchase or inherited", line))
				}
			}

		case "buy":
			if !inventoryLabel(symbol) {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: buy requires an uppercase equity symbol", line))
			}
			shares, err := parseBrokerageCSVShares(cols.cell(rec, cols.shares), false)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			price, err := cols.parseDollar(cols.cell(rec, cols.price), false)
			if err != nil || price.cents <= 0 {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: buy requires a positive USD price", line))
			}
			comm, err := parseOptionalFee()
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			gross, err := shareValue(shares, price)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			totalCost, err := addMoney(gross, comm)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			if rawAmt := cols.cell(rec, cols.amount); rawAmt != "" {
				amt, err := cols.parseDollar(rawAmt, true)
				if err != nil {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: amount: %w", line, err))
				}
				absAmt := amt.cents
				if absAmt < 0 {
					absAmt = -absAmt
				}
				if absAmt != totalCost.cents {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: buy amount %s disagrees with shares*price + commission (%s)", line, amt, totalCost))
				}
			}
			row.shares, row.hasShares = shares, true
			row.price, row.hasPrice = price, true
			row.commission, row.hasCommission = comm, true
			row.amount, row.hasAmount = USDFromCents(-totalCost.cents), true

		case "sell":
			if !inventoryLabel(symbol) {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: sell requires an uppercase equity symbol", line))
			}
			shares, err := parseBrokerageCSVShares(cols.cell(rec, cols.shares), true)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			price, err := cols.parseDollar(cols.cell(rec, cols.price), false)
			if err != nil || price.cents <= 0 {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: sell requires a positive USD price", line))
			}
			comm, err := parseOptionalFee()
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			gross, err := shareValue(shares, price)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			netProceeds := USDFromCents(gross.cents - comm.cents)
			if netProceeds.cents < 0 {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: commission exceeds gross sale proceeds", line))
			}
			if rawAmt := cols.cell(rec, cols.amount); rawAmt != "" {
				amt, err := cols.parseDollar(rawAmt, true)
				if err != nil {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: amount: %w", line, err))
				}
				if amt.cents != netProceeds.cents {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: sell amount %s disagrees with shares*price - commission (%s)", line, amt, netProceeds))
				}
			}
			row.shares, row.hasShares = shares, true
			row.price, row.hasPrice = price, true
			row.commission, row.hasCommission = comm, true
			row.amount, row.hasAmount = netProceeds, true

		case "dividend":
			if !inventoryLabel(symbol) {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: dividend requires an uppercase paying symbol", line))
			}
			if rawShares := cols.cell(rec, cols.shares); rawShares != "" {
				if q, err := parseBrokerageCSVShares(rawShares, false); err == nil && q.cmp(ShareQuantity{}) > 0 {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: dividend row includes positive shares; use drip/reinvestment action", line))
				}
			}
			amt, err := cols.parseDollar(cols.cell(rec, cols.amount), true)
			if err != nil || amt.cents <= 0 {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: dividend requires a positive USD amount", line))
			}
			tc, err := normalizeDividendTaxCharacter(taxCharRaw)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			row.amount, row.hasAmount = amt, true
			row.taxCharacter = tc

		case "drip":
			if !inventoryLabel(symbol) {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: drip requires an uppercase paying symbol", line))
			}
			shares, err := parseBrokerageCSVShares(cols.cell(rec, cols.shares), false)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			price, err := cols.parseDollar(cols.cell(rec, cols.price), false)
			if err != nil || price.cents <= 0 {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: drip requires a positive USD price", line))
			}
			comm, err := parseOptionalFee()
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			gross, err := shareValue(shares, price)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			reinvestCost, err := addMoney(gross, comm)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			divAmount := reinvestCost
			if rawAmt := cols.cell(rec, cols.amount); rawAmt != "" {
				amt, err := cols.parseDollar(rawAmt, true)
				if err != nil || amt.cents == 0 {
					return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: drip requires a nonzero USD amount when supplied", line))
				}
				if amt.cents < 0 {
					if -amt.cents != reinvestCost.cents {
						return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: drip amount %s disagrees with shares*price + commission (%s)", line, amt, reinvestCost))
					}
					divAmount = reinvestCost
				} else {
					if amt.cents < reinvestCost.cents {
						return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: drip purchase and commission (%s) exceed dividend proceeds (%s)", line, reinvestCost, amt))
					}
					divAmount = amt
				}
			}
			tc, err := normalizeDividendTaxCharacter(taxCharRaw)
			if err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: %w", line, err))
			}
			row.shares, row.hasShares = shares, true
			row.price, row.hasPrice = price, true
			row.commission, row.hasCommission = comm, true
			row.amount, row.hasAmount = divAmount, true
			row.taxCharacter = tc

		case "interest":
			amt, err := cols.parseDollar(cols.cell(rec, cols.amount), true)
			if err != nil || amt.cents <= 0 {
				return nil, contractjson.Invalid(fmt.Errorf("CSV line %d: interest requires a positive USD amount", line))
			}
			row.symbol = ""
			row.amount, row.hasAmount = amt, true
		}

		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, contractjson.Invalid(errors.New("CSV requires at least one brokerage statement row"))
	}
	return rows, nil
}

func normalizeDividendTaxCharacter(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "unknown":
		return "unknown", nil
	case "ordinary", "nonqualified":
		return "ordinary", nil
	case "qualified":
		return "qualified", nil
	default:
		return "", errors.New("taxCharacter must be unknown, ordinary, or qualified")
	}
}

func splitSellLegID(id string) (base string, leg int, ok bool) {
	idx := strings.LastIndex(id, "#lot-")
	if idx <= 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(id[idx+5:])
	if err != nil || n < 1 {
		return "", 0, false
	}
	return id[:idx], n, true
}

func addShares(a, b ShareQuantity) (ShareQuantity, error) {
	micros := int64(a.micros) + int64(b.micros)
	carry := int64(0)
	if micros >= sharesPerUnit {
		carry = 1
		micros -= sharesPerUnit
	}
	if a.whole > math.MaxInt64-b.whole || a.whole+b.whole > math.MaxInt64-carry {
		return ShareQuantity{}, errors.New("share quantity exceeds signed 64-bit range")
	}
	return ShareQuantity{whole: a.whole + b.whole + carry, micros: int32(micros)}, nil
}

type brokerageHistoryIndex struct {
	executions    map[string]*BrokerageExecution
	multiLegSells map[string][]*BrokerageExecution
	dividends     map[string]*BrokerageDividendReceipt
	interests     map[string]*BrokerageInterestReceipt
	transfers     map[string]*BrokerageLotMovement
	splits        map[string]*BrokerageSplitReceipt
	openingLots   map[string]InvestmentHolding
	seenLots      map[string]bool
	usedIDs       map[string]bool
	hasActivity   bool
}

func buildBrokerageHistoryIndex(history []InvestmentAccountDetail) brokerageHistoryIndex {
	idx := brokerageHistoryIndex{
		executions:    map[string]*BrokerageExecution{},
		multiLegSells: map[string][]*BrokerageExecution{},
		dividends:     map[string]*BrokerageDividendReceipt{},
		interests:     map[string]*BrokerageInterestReceipt{},
		transfers:     map[string]*BrokerageLotMovement{},
		splits:        map[string]*BrokerageSplitReceipt{},
		openingLots:   map[string]InvestmentHolding{},
		seenLots:      map[string]bool{},
		usedIDs:       map[string]bool{},
	}
	type legEntry struct {
		num  int
		exec *BrokerageExecution
	}
	rawLegs := map[string][]legEntry{}

	for _, d := range history {
		if d.isBrokerageActivity() {
			idx.hasActivity = true
		}
		if d.Execution != nil {
			execCopy := *d.Execution
			idx.executions[execCopy.Trade.ID] = &execCopy
			idx.usedIDs[execCopy.Trade.ID] = true
			if base, num, ok := splitSellLegID(execCopy.Trade.ID); ok && execCopy.Trade.Side == "sell" {
				rawLegs[base] = append(rawLegs[base], legEntry{num: num, exec: &execCopy})
				idx.usedIDs[base] = true
			}
		}
		if d.Dividend != nil {
			divCopy := *d.Dividend
			idx.dividends[divCopy.Dividend.ID] = &divCopy
			idx.usedIDs[divCopy.Dividend.ID] = true
		}
		if d.Interest != nil {
			intCopy := *d.Interest
			idx.interests[intCopy.Interest.ID] = &intCopy
			idx.usedIDs[intCopy.Interest.ID] = true
		}
		if d.Transfer != nil {
			trCopy := *d.Transfer
			idx.transfers[trCopy.Transfer.ID] = &trCopy
			idx.usedIDs[trCopy.Transfer.ID] = true
		}
		if d.Split != nil {
			spCopy := *d.Split
			idx.splits[spCopy.Split.ID] = &spCopy
			idx.usedIDs[spCopy.Split.ID] = true
		}
		for _, h := range d.Account.Holdings {
			if h.Lot == nil {
				continue
			}
			lotID := h.Lot.ID
			if !idx.seenLots[lotID] && !d.isBrokerageActivity() {
				idx.openingLots[lotID] = h
				idx.usedIDs[lotID] = true
			}
			idx.seenLots[lotID] = true
		}
	}
	for base, entries := range rawLegs {
		slices.SortFunc(entries, func(a, b legEntry) int { return cmp.Compare(a.num, b.num) })
		legs := make([]*BrokerageExecution, len(entries))
		for i, e := range entries {
			legs[i] = e.exec
		}
		idx.multiLegSells[base] = legs
	}
	return idx
}

func (idx brokerageHistoryIndex) candidatesForRow(r parsedBrokerageRow) []string {
	var out []string
	switch r.kind {
	case "opening_lot":
		for id, orig := range idx.openingLots {
			if orig.Symbol == r.symbol && orig.Lot.Acquired == r.date && orig.Lot.Quantity() == r.shares && orig.CostBasis != nil && *orig.CostBasis == r.costBasis {
				out = append(out, id)
			}
		}
	case "buy":
		for id, e := range idx.executions {
			if e.Trade.Side == "buy" && e.Trade.Date == r.date && e.Trade.Symbol == r.symbol && e.Trade.Quantity() == r.shares && e.Trade.Price == r.price && e.Trade.Commission == r.commission {
				out = append(out, id)
			}
		}
	case "sell":
		for id, e := range idx.executions {
			if _, _, isLeg := splitSellLegID(id); isLeg {
				continue
			}
			if e.Trade.Side == "sell" && e.Trade.Date == r.date && e.Trade.Symbol == r.symbol && e.Trade.Quantity() == r.shares && e.Trade.Price == r.price && e.Trade.Commission == r.commission {
				out = append(out, id)
			}
		}
		for base, legs := range idx.multiLegSells {
			if matchesStoredMultiLegSell(legs, r, nil) {
				out = append(out, base)
			}
		}
	case "dividend":
		for id, d := range idx.dividends {
			if d.Dividend.Reinvestment == nil && d.Dividend.Date == r.date && d.Dividend.Symbol == r.symbol && d.Dividend.Amount == r.amount && d.Dividend.TaxCharacter == r.taxCharacter {
				out = append(out, id)
			}
		}
	case "drip":
		for id, d := range idx.dividends {
			if d.Dividend.Reinvestment != nil && d.Dividend.Date == r.date && d.Dividend.Symbol == r.symbol && d.Dividend.Amount == r.amount && d.Dividend.TaxCharacter == r.taxCharacter && d.Dividend.Reinvestment.Quantity() == r.shares && d.Dividend.Reinvestment.Price == r.price && d.Dividend.Reinvestment.Commission == r.commission {
				out = append(out, id)
			}
		}
	case "interest":
		for id, intr := range idx.interests {
			if intr.Interest.Date == r.date && intr.Interest.Amount == r.amount {
				out = append(out, id)
			}
		}
	}
	slices.Sort(out)
	if out == nil {
		return []string{}
	}
	return out
}

func matchesStoredMultiLegSell(legs []*BrokerageExecution, r parsedBrokerageRow, selections []BrokerageLotSelection) bool {
	if len(legs) == 0 {
		return false
	}
	var totalShares ShareQuantity
	var totalComm int64
	for i, leg := range legs {
		_, num, ok := splitSellLegID(leg.Trade.ID)
		if !ok || num != i+1 || leg.Trade.Side != "sell" || leg.Trade.Date != r.date || leg.Trade.Symbol != r.symbol || leg.Trade.Price != r.price {
			return false
		}
		var err error
		totalShares, err = addShares(totalShares, leg.Trade.Quantity())
		if err != nil {
			return false
		}
		totalComm += leg.Trade.Commission.cents
	}
	if totalShares != r.shares || totalComm != r.commission.cents {
		return false
	}
	if len(selections) > 0 {
		if len(selections) != len(legs) {
			return false
		}
		for i, sel := range selections {
			if sel.LotID != legs[i].Trade.LotID || sel.Shares != legs[i].Trade.Quantity() {
				return false
			}
		}
	}
	return true
}

func lotReliefFromExecution(e *BrokerageExecution) BrokerageLotRelief {
	return BrokerageLotRelief{
		LotID:           e.Trade.LotID,
		Shares:          e.Trade.Quantity(),
		Acquired:        e.Acquired,
		Term:            e.Term,
		AcquisitionType: e.AcquisitionType,
		AllocatedBasis:  e.AllocatedBasis,
		RealizedGain:    e.RealizedGain,
	}
}

func loadBrokerageCSVRefs(tx household.Reader, account string) (map[string]string, error) {
	rows, err := storage.Scan(tx, "receipt", brokerageCSVRefKind, account)
	if err != nil {
		return nil, err
	}
	saved := make(map[string]string, len(rows))
	for _, r := range rows {
		if len(r.Parts) == 3 {
			if token, id, ok := strings.Cut(r.Parts[2], ":"); ok && token != "" && id != "" {
				saved[token] = id
			}
		}
	}
	return saved, nil
}

func saveBrokerageCSVRef(tx household.Writer, account, token, id string) error {
	return storage.Put(tx, storage.K("receipt", brokerageCSVRefKind, account, token+":"+id), struct{}{})
}

func resolvePolicyLotSelections(current InvestmentAccount, symbol, sellDate string, qty ShareQuantity, policy string) ([]BrokerageLotSelection, error) {
	var candidates []InvestmentHolding
	for _, h := range current.Holdings {
		if h.Lot != nil && h.Symbol == symbol && h.Lot.Quantity().cmp(ShareQuantity{}) > 0 && h.Lot.Acquired <= sellDate {
			candidates = append(candidates, h)
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no open %s lots acquired on or before %s", symbol, sellDate)
	}
	switch policy {
	case "fifo":
		slices.SortFunc(candidates, func(a, b InvestmentHolding) int {
			if c := cmp.Compare(a.Lot.Acquired, b.Lot.Acquired); c != 0 {
				return c
			}
			return cmp.Compare(a.Lot.ID, b.Lot.ID)
		})
	case "lifo":
		slices.SortFunc(candidates, func(a, b InvestmentHolding) int {
			if c := cmp.Compare(b.Lot.Acquired, a.Lot.Acquired); c != 0 {
				return c
			}
			return cmp.Compare(b.Lot.ID, a.Lot.ID)
		})
	case "hifo":
		slices.SortFunc(candidates, func(a, b InvestmentHolding) int {
			lhs := new(big.Int).Mul(big.NewInt(a.CostBasis.cents), b.Lot.Quantity().units())
			rhs := new(big.Int).Mul(big.NewInt(b.CostBasis.cents), a.Lot.Quantity().units())
			if c := rhs.Cmp(lhs); c != 0 {
				return c
			}
			if c := cmp.Compare(a.Lot.Acquired, b.Lot.Acquired); c != 0 {
				return c
			}
			return cmp.Compare(a.Lot.ID, b.Lot.ID)
		})
	default:
		return nil, fmt.Errorf("unsupported lotReliefPolicy %q", policy)
	}

	remaining := qty
	var selections []BrokerageLotSelection
	for _, h := range candidates {
		if remaining.cmp(ShareQuantity{}) <= 0 {
			break
		}
		avail := h.Lot.Quantity()
		take := avail
		if remaining.cmp(avail) < 0 {
			take = remaining
		}
		selections = append(selections, BrokerageLotSelection{LotID: h.Lot.ID, Shares: take})
		remaining = remaining.remaining(take)
	}
	if remaining.cmp(ShareQuantity{}) > 0 {
		return nil, fmt.Errorf("sell of %s %s shares exceeds total open shares acquired on or before %s", qty, symbol, sellDate)
	}
	return selections, nil
}

func validateExplicitLotSelections(current InvestmentAccount, symbol, sellDate string, qty ShareQuantity, selections []BrokerageLotSelection) error {
	if len(selections) == 0 {
		return errors.New("lotSelections entry must include at least one lot")
	}
	open := map[string]InvestmentHolding{}
	for _, h := range current.Holdings {
		if h.Lot != nil {
			open[h.Lot.ID] = h
		}
	}
	seenLots := map[string]bool{}
	var sum ShareQuantity
	for _, sel := range selections {
		if !inventoryLabel(sel.LotID) {
			return errors.New("lotSelection requires a valid lotId")
		}
		if sel.Shares.cmp(ShareQuantity{}) <= 0 {
			return fmt.Errorf("lotSelection %q requires positive shares", sel.LotID)
		}
		if seenLots[sel.LotID] {
			return fmt.Errorf("lotSelection %q appears more than once for the same sale", sel.LotID)
		}
		seenLots[sel.LotID] = true
		h, ok := open[sel.LotID]
		if !ok {
			return fmt.Errorf("no open lot with ID %q", sel.LotID)
		}
		if h.Symbol != symbol {
			return fmt.Errorf("lot %q holds %s, not %s", sel.LotID, h.Symbol, symbol)
		}
		if h.Lot.Acquired > sellDate {
			return fmt.Errorf("lot %q was acquired on %s after sale date %s", sel.LotID, h.Lot.Acquired, sellDate)
		}
		if h.Lot.Quantity().cmp(sel.Shares) < 0 {
			return fmt.Errorf("lot %q has %s shares available, less than requested %s", sel.LotID, h.Lot.Quantity(), sel.Shares)
		}
		var err error
		sum, err = addShares(sum, sel.Shares)
		if err != nil {
			return err
		}
	}
	if sum != qty {
		return fmt.Errorf("lotSelections total %s shares does not equal sale quantity %s", sum, qty)
	}
	return nil
}

func allocateCommissionAcrossLegs(total USD, legs []BrokerageLotSelection, totalShares ShareQuantity) []USD {
	out := make([]USD, len(legs))
	if len(legs) == 0 || total.cents == 0 {
		return out
	}
	if len(legs) == 1 {
		out[0] = total
		return out
	}
	totalUnits := totalShares.units()
	remaining := total.cents
	for i := 0; i < len(legs)-1; i++ {
		n := new(big.Int).Mul(big.NewInt(total.cents), legs[i].Shares.units())
		part := roundRatio(n, totalUnits).Int64()
		if part > remaining {
			part = remaining
		}
		out[i] = USDFromCents(part)
		remaining -= part
	}
	out[len(legs)-1] = USDFromCents(remaining)
	return out
}

func applyBrokerageOpeningLot(current InvestmentAccountDetail, r parsedBrokerageRow, activityID string) (InvestmentAccountDetail, error) {
	a := current.Account
	if a.Kind != "brokerage" || current.HoldingsStatus != "reconciled" {
		return current, errors.New("select a fully itemized taxable brokerage with a known balance")
	}
	pos, err := brokeragePositions(a, false)
	if err != nil {
		return current, err
	}
	if _, exists := pos.lots[activityID]; exists {
		return current, fmt.Errorf("duplicate lot %q", activityID)
	}
	val := r.costBasis
	if r.marketValue != nil {
		val = *r.marketValue
	} else if r.hasPrice {
		val, err = shareValue(r.shares, r.price)
		if err != nil {
			return current, err
		}
	}
	basis := r.costBasis
	lot := &BrokerageLot{ID: activityID, Acquired: r.date, AcquisitionType: r.acquisitionType}
	lot.SetQuantity(r.shares)
	a.Holdings = slices.Clone(a.Holdings)
	a.Holdings = append(a.Holdings, InvestmentHolding{
		Name:                r.symbol,
		Symbol:              r.symbol,
		Value:               val,
		AssetClass:          "us_equity",
		CostBasis:           &basis,
		Lot:                 lot,
		RecentPurchaseDates: []string{r.date},
	})
	bal, _ := a.Balance.Value()
	bal, err = addMoney(bal, val)
	if err != nil {
		return current, err
	}
	if r.date > a.AsOf {
		a.AsOf = r.date
	}
	a.Balance = KnownBalance(bal)
	return investmentDetail(a, nextCounterRevision(current.Revision))
}

type brokeragePlannedOp struct {
	kind       string
	openingRow *parsedBrokerageRow
	activityID string
	trades     []BrokerageTrade
	dividend   *BrokerageDividend
	interest   *BrokerageInterest
}

type brokerageSavedRef struct {
	token string
	id    string
}

func validateBrokerageStatementRequest(q BrokerageStatementRequest) (string, error) {
	if !inventoryLabel(q.Account) {
		return "", contractjson.At("account", errors.New("supply an account ID"))
	}
	if err := validateRequiredCounterRevision("revision", q.Revision); err != nil {
		return "", err
	}
	if strings.TrimSpace(q.Statement) == "" {
		return "", contractjson.At("statement", errors.New("supply a brokerage statement payload"))
	}
	if q.CSVPreset != "" && q.CSVMapping != nil {
		return "", contractjson.At("csvPreset", errors.New("csvPreset and csvMapping are mutually exclusive"))
	}
	if len(q.SecurityAliases) > 0 {
		if q.CSVPreset != "" || q.CSVMapping != nil {
			return "", contractjson.At("securityAliases", errors.New("securityAliases is only supported for OFX/QFX investment statements"))
		}
		if _, err := normalizeSecurityAliases(q.SecurityAliases); err != nil {
			return "", err
		}
	}
	if q.CSVPreset != "" {
		if _, _, err := validateBrokeragePresetOption(q.CSVPreset); err != nil {
			return "", err
		}
	}
	policy := q.LotReliefPolicy
	if policy == "" {
		policy = "spec_id"
	}
	switch policy {
	case "spec_id", "fifo", "lifo", "hifo":
	default:
		return "", contractjson.At("lotReliefPolicy", errors.New("lotReliefPolicy must be spec_id, fifo, lifo, or hifo"))
	}
	if policy != "spec_id" && len(q.LotSelections) > 0 {
		return "", contractjson.At("lotSelections", errors.New("lotSelections is only supported when lotReliefPolicy is spec_id"))
	}
	return policy, nil
}

func buildRowDisplay(r parsedBrokerageRow) BrokerageStatementRow {
	row := BrokerageStatementRow{
		CSVLine:    r.line,
		ActivityID: r.id,
		Date:       r.date,
		Kind:       r.kind,
		Symbol:     r.symbol,
		Status:     "new",
	}
	if r.hasShares {
		q := r.shares
		row.Shares = &q
	}
	if r.hasPrice {
		p := r.price
		row.Price = &p
	}
	if r.hasCommission {
		c := r.commission
		row.Commission = &c
	}
	if r.hasAmount {
		a := r.amount
		row.Amount = &a
	}
	return row
}

func reviewBrokerageStatement(tx household.Reader, q BrokerageStatementRequest) (BrokerageStatementResult, []brokeragePlannedOp, []brokerageSavedRef, error) {
	policy, err := validateBrokerageStatementRequest(q)
	if err != nil {
		return BrokerageStatementResult{}, nil, nil, err
	}
	var (
		parsedRows     []parsedBrokerageRow
		resolvedPreset string
		fileDigest     string
		ofxStmt        parsedOFXInvestmentStatement
	)
	if q.CSVPreset != "" {
		resolvedPreset, parsedRows, err = parseBrokerageCSVPreset(q.Statement, q.CSVPreset)
		if err != nil {
			return BrokerageStatementResult{}, nil, nil, err
		}
		fileDigest = csvReviewDigest([]any{"brokerage-csv-preset-reference-v1", q.Account, resolvedPreset, q.Statement})
	} else if q.CSVMapping != nil {
		parsedRows, err = parseBrokerageCSV(q.Statement, *q.CSVMapping)
		if err != nil {
			return BrokerageStatementResult{}, nil, nil, err
		}
		fileDigest = csvReviewDigest([]any{"brokerage-csv-reference-v1", q.Account, *q.CSVMapping, q.Statement})
	} else {
		ofxStmt, err = parseOFXInvestmentStatement(q.Statement, q.SecurityAliases)
		if err != nil {
			return BrokerageStatementResult{}, nil, nil, err
		}
		parsedRows = ofxStmt.rows
	}

	current, err := readInvestmentAccount(tx, q.Account)
	if err != nil {
		return BrokerageStatementResult{}, nil, nil, err
	}
	if current.Account.Archived {
		return BrokerageStatementResult{}, nil, nil, contractjson.At("account", errors.New("cannot import brokerage statements into an archived account"))
	}
	if current.Account.Kind != "brokerage" {
		return BrokerageStatementResult{}, nil, nil, contractjson.At("account", errors.New("select a taxable USD brokerage account"))
	}
	if current.HoldingsStatus != "reconciled" {
		return BrokerageStatementResult{}, nil, nil, contractjson.At("account", errors.New("select a fully itemized taxable brokerage with a known balance"))
	}
	if _, err := brokeragePositions(current.Account, false); err != nil {
		return BrokerageStatementResult{}, nil, nil, contractjson.At("account", err)
	}
	qRev := parseCanonicalCounterRevision(q.Revision)
	currRev := parseCanonicalCounterRevision(current.Revision)
	if qRev == 0 || qRev > currRev {
		return BrokerageStatementResult{}, nil, nil, fmt.Errorf("%w: account %q is at revision %s", ErrRevisionConflict, q.Account, current.Revision)
	}

	history, err := readValuations(tx, q.Account)
	if err != nil {
		return BrokerageStatementResult{}, nil, nil, err
	}
	histIdx := buildBrokerageHistoryIndex(history)
	if resolvedPreset != "" {
		flagOverlappingPresetRows(parsedRows, histIdx)
	}
	savedRefs, err := loadBrokerageCSVRefs(tx, q.Account)
	if err != nil {
		return BrokerageStatementResult{}, nil, nil, err
	}

	result := BrokerageStatementResult{
		Account:   q.Account,
		Revision:  current.Revision,
		CSVPreset: resolvedPreset,
		Ready:     true,
		Rows:      make([]BrokerageStatementRow, len(parsedRows)),
	}

	// Pass 1: Resolve row identities (including no-silent-collision review for ID-less CSV rows).
	usedChoiceTokens := 0
	usedRowIDs := map[string]int{}
	var pendingRefs []brokerageSavedRef
	resolvedIDs := make([]string, len(parsedRows))

	for i, r := range parsedRows {
		row := buildRowDisplay(r)
		if r.unsupportedReason != "" {
			row.Status = "unsupported-row"
			row.Reason = r.unsupportedReason
			result.Ready = false
			result.Rows[i] = row
			continue
		}

		activityID := r.id
		if activityID == "" {
			token := csvReviewDigest([2]string{fileDigest, strconv.Itoa(r.line)})
			candidates := histIdx.candidatesForRow(r)
			savedID := savedRefs[token]
			candVersion := csvReviewDigest([]any{
				token, r.kind, r.date, r.symbol, r.shares.String(),
				r.price.cents, r.commission.cents, r.amount.cents, r.costBasis.cents, candidates,
			})
			rev := &CSVReferenceReview{
				RowToken:         token,
				CandidateVersion: candVersion,
				CandidateFITIDs:  candidates,
				SavedFITID:       savedID,
			}
			row.ReferenceReview = rev
			resolution := savedID
			if choice, supplied := q.RowReferences[token]; supplied {
				usedChoiceTokens++
				if err := validateBrokerageReferenceChoice(rev, choice, histIdx); err != nil {
					return BrokerageStatementResult{}, nil, nil, contractjson.At("rowReferences", fmt.Errorf("line %d: %w", r.line, err))
				}
				resolution = choice.FITID
				if savedID == "" {
					pendingRefs = append(pendingRefs, brokerageSavedRef{token: token, id: resolution})
				}
			}
			if resolution == "" {
				row.Status = "needs-reference"
				row.Reason = "review this source row and match a candidate or assign a new durable reference"
				result.Ready = false
				result.Rows[i] = row
				continue
			}
			activityID = resolution
			row.ActivityID = activityID
		}

		if firstLine, dup := usedRowIDs[activityID]; dup {
			if r.line > 0 {
				return BrokerageStatementResult{}, nil, nil, contractjson.Invalid(fmt.Errorf("CSV line %d: duplicate activity ID %q also used on line %d", r.line, activityID, firstLine))
			}
			return BrokerageStatementResult{}, nil, nil, contractjson.Invalid(fmt.Errorf("duplicate activity ID %q in statement", activityID))
		}
		usedRowIDs[activityID] = r.line
		resolvedIDs[i] = activityID
		result.Rows[i] = row
	}
	if usedChoiceTokens != len(q.RowReferences) {
		return BrokerageStatementResult{}, nil, nil, contractjson.At("rowReferences", errors.New("rowReferences contains a token outside the current account, source or mapping; preview again"))
	}

	// Verify every key in lotSelections targets a resolved sell row in this statement.
	sellIDs := map[string]bool{}
	for i, r := range parsedRows {
		if r.kind == "sell" && resolvedIDs[i] != "" {
			sellIDs[resolvedIDs[i]] = true
		}
	}
	for id := range q.LotSelections {
		if !sellIDs[id] {
			return BrokerageStatementResult{}, nil, nil, contractjson.At("lotSelections", fmt.Errorf("lotSelections references unknown or non-sell activity ID %q", id))
		}
	}

	// Pass 2: Evaluate rows in chronological execution order (opening_lot rows first,
	// then non-opening rows stably ordered by date ascending) against a simulated copy
	// of the account state so intra-statement cash and lot dependencies work seamlessly.
	order := make([]int, len(parsedRows))
	for i := range parsedRows {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		ra, rb := parsedRows[a], parsedRows[b]
		ao, bo := 1, 1
		if ra.kind == "opening_lot" {
			ao = 0
		}
		if rb.kind == "opening_lot" {
			bo = 0
		}
		if ao != bo {
			return cmp.Compare(ao, bo)
		}
		return cmp.Compare(ra.date, rb.date)
	})

	sim := current
	if prior := brokeragePositionBaseline(history, current.Revision); prior != nil {
		if err := matchTradePositions(current.Account, *prior, false); err != nil {
			return BrokerageStatementResult{}, nil, nil, err
		}
	}
	simHasActivity := histIdx.hasActivity
	simSeenLots := make(map[string]bool, len(histIdx.seenLots))
	for k, v := range histIdx.seenLots {
		simSeenLots[k] = v
	}

	var planned []brokeragePlannedOp
	for _, idx := range order {
		r := parsedRows[idx]
		row := &result.Rows[idx]
		if row.Status == "unsupported-row" || row.Status == "needs-reference" {
			continue
		}
		activityID := resolvedIDs[idx]

		// Check historical duplicates and conflicts BEFORE resolving open lots.
		dupStatus, dupRelief, conflictReason := checkBrokerageHistoryDuplicate(histIdx, r, activityID, q.LotSelections[activityID])
		switch dupStatus {
		case "duplicate":
			row.Status = "duplicate"
			row.LotRelief = dupRelief
			result.DuplicateCount++
			continue
		case "conflict":
			row.Status = "conflict"
			row.Reason = conflictReason
			result.Ready = false
			continue
		}

		// Execute simulated transition for new activity.
		switch r.kind {
		case "opening_lot":
			if simHasActivity {
				row.Status = "conflict"
				row.Reason = "cannot add a new opening lot after brokerage activities have already been posted to this account"
				result.Ready = false
				continue
			}
			if simSeenLots[activityID] {
				row.Status = "conflict"
				row.Reason = "opening lot ID conflicts with an existing or previously observed lot"
				result.Ready = false
				continue
			}
			next, err := applyBrokerageOpeningLot(sim, r, activityID)
			if err != nil {
				row.Status = "conflict"
				row.Reason = err.Error()
				result.Ready = false
				continue
			}
			sim = next
			simSeenLots[activityID] = true
			rowCopy := r
			planned = append(planned, brokeragePlannedOp{kind: "opening_lot", openingRow: &rowCopy, activityID: activityID})

		case "buy":
			if simSeenLots[activityID] {
				row.Status = "conflict"
				row.Reason = "purchase ID conflicts with an existing or previously observed lot"
				result.Ready = false
				continue
			}
			trade := BrokerageTrade{ID: activityID, Date: r.date, Side: "buy", Symbol: r.symbol, Price: r.price, Commission: r.commission}
			trade.SetQuantity(r.shares)
			if err := trade.validate(); err != nil {
				row.Status = "conflict"
				row.Reason = err.Error()
				result.Ready = false
				continue
			}
			next, err := applyBrokerageTrade(sim, trade)
			if err != nil {
				row.Status = "conflict"
				row.Reason = err.Error()
				result.Ready = false
				continue
			}
			sim = next
			simHasActivity = true
			simSeenLots[activityID] = true
			planned = append(planned, brokeragePlannedOp{kind: "buy", activityID: activityID, trades: []BrokerageTrade{trade}})

		case "sell":
			var selections []BrokerageLotSelection
			if policy == "spec_id" {
				sel, ok := q.LotSelections[activityID]
				if !ok || len(sel) == 0 {
					row.Status = "needs-lot-selection"
					row.Reason = "sell requires explicit lotSelections under IRC section 1012 spec_id policy (or opt in to lotReliefPolicy fifo, lifo, or hifo)"
					result.Ready = false
					continue
				}
				if err := validateExplicitLotSelections(sim.Account, r.symbol, r.date, r.shares, sel); err != nil {
					row.Status = "conflict"
					row.Reason = err.Error()
					result.Ready = false
					continue
				}
				selections = sel
			} else {
				sel, err := resolvePolicyLotSelections(sim.Account, r.symbol, r.date, r.shares, policy)
				if err != nil {
					row.Status = "conflict"
					row.Reason = err.Error()
					result.Ready = false
					continue
				}
				selections = sel
			}

			legComms := allocateCommissionAcrossLegs(r.commission, selections, r.shares)
			trades := make([]BrokerageTrade, 0, len(selections))
			reliefs := make([]BrokerageLotRelief, 0, len(selections))
			simTemp := sim
			var legErr error
			for li, sel := range selections {
				legID := activityID
				if len(selections) > 1 {
					legID = fmt.Sprintf("%s#lot-%d", activityID, li+1)
					_, usedInStmt := usedRowIDs[legID]
					if histIdx.usedIDs[legID] || usedInStmt {
						legErr = fmt.Errorf("derived multi-lot leg ID %q conflicts with an existing activity ID", legID)
						break
					}
				}
				t := BrokerageTrade{ID: legID, Date: r.date, Side: "sell", Symbol: r.symbol, LotID: sel.LotID, Price: r.price, Commission: legComms[li]}
				t.SetQuantity(sel.Shares)
				if err := t.validate(); err != nil {
					legErr = err
					break
				}
				next, err := applyBrokerageTrade(simTemp, t)
				if err != nil {
					legErr = err
					break
				}
				simTemp = next
				trades = append(trades, t)
				reliefs = append(reliefs, lotReliefFromExecution(next.Execution))
			}
			if legErr != nil {
				row.Status = "conflict"
				row.Reason = legErr.Error()
				result.Ready = false
				continue
			}
			sim = simTemp
			simHasActivity = true
			row.LotRelief = reliefs
			planned = append(planned, brokeragePlannedOp{kind: "sell", activityID: activityID, trades: trades})

		case "dividend", "drip":
			div := BrokerageDividend{
				ID:           activityID,
				Date:         r.date,
				Symbol:       r.symbol,
				Amount:       r.amount,
				TaxCharacter: r.taxCharacter,
			}
			if r.kind == "drip" {
				if simSeenLots[activityID] {
					row.Status = "conflict"
					row.Reason = "drip ID conflicts with an existing or previously observed lot"
					result.Ready = false
					continue
				}
				reinv := &BrokerageReinvestment{Price: r.price, Commission: r.commission}
				reinv.SetQuantity(r.shares)
				div.Reinvestment = reinv
			}
			if err := div.validate(); err != nil {
				row.Status = "conflict"
				row.Reason = err.Error()
				result.Ready = false
				continue
			}
			next, err := applyBrokerageDividend(sim, div)
			if err != nil {
				row.Status = "conflict"
				row.Reason = err.Error()
				result.Ready = false
				continue
			}
			sim = next
			simHasActivity = true
			if r.kind == "drip" {
				simSeenLots[activityID] = true
			}
			divCopy := div
			planned = append(planned, brokeragePlannedOp{kind: r.kind, activityID: activityID, dividend: &divCopy})

		case "interest":
			intr := BrokerageInterest{ID: activityID, Date: r.date, Amount: r.amount}
			next, err := applyBrokerageInterest(sim, intr)
			if err != nil {
				row.Status = "conflict"
				row.Reason = err.Error()
				result.Ready = false
				continue
			}
			sim = next
			simHasActivity = true
			intrCopy := intr
			planned = append(planned, brokeragePlannedOp{kind: "interest", activityID: activityID, interest: &intrCopy})
		}
	}

	// Optimistic concurrency check: allow exact all-duplicate retries on an earlier revision,
	// while failing closed with ErrRevisionConflict whenever any new or unresolved row exists.
	if q.Revision != current.Revision {
		allDuplicate := result.Ready && len(planned) == 0 && len(parsedRows) > 0 && result.DuplicateCount == len(parsedRows)
		if !allDuplicate {
			return BrokerageStatementResult{}, nil, nil, fmt.Errorf("%w: account %q is at revision %s", ErrRevisionConflict, q.Account, current.Revision)
		}
	}

	if ofxStmt.hasPosList {
		recon, err := reconcileOFXPositions(ofxStmt.positions, sim.Account)
		if err != nil {
			return BrokerageStatementResult{}, nil, nil, err
		}
		result.PositionReconciliation = recon
	}

	return result, planned, pendingRefs, nil
}

func validateBrokerageReferenceChoice(rev *CSVReferenceReview, choice CSVReferenceChoice, histIdx brokerageHistoryIndex) error {
	id := choice.FITID
	if !inventoryLabel(id) {
		return errors.New("supply a nonempty durable fitId without control characters or surrounding spaces")
	}
	if choice.Action != "new" && choice.Action != "match" {
		return errors.New("choose action new or match")
	}
	if rev.SavedFITID != "" {
		if id != rev.SavedFITID {
			return errors.New("this source row already identifies another activity")
		}
		return nil
	}
	if choice.CandidateVersion != rev.CandidateVersion {
		return errors.New("candidateVersion does not match current evidence; preview the statement again")
	}
	if choice.Action == "match" {
		if !slices.Contains(rev.CandidateFITIDs, id) {
			return errors.New("match requires one exact candidate for this account and activity")
		}
		return nil
	}
	if histIdx.usedIDs[id] || histIdx.seenLots[id] {
		return errors.New("new fitId is already in use; review existing candidates")
	}
	return nil
}

func checkBrokerageHistoryDuplicate(histIdx brokerageHistoryIndex, r parsedBrokerageRow, activityID string, selections []BrokerageLotSelection) (status string, relief []BrokerageLotRelief, reason string) {
	if _, ok := histIdx.transfers[activityID]; ok {
		return "conflict", nil, "this brokerage ID identifies an in-kind lot transfer"
	}
	if _, ok := histIdx.splits[activityID]; ok {
		return "conflict", nil, "this brokerage ID identifies a stock split"
	}
	switch r.kind {
	case "opening_lot":
		if _, ok := histIdx.executions[activityID]; ok {
			return "conflict", nil, "this brokerage activity ID already identifies a trade"
		}
		if _, ok := histIdx.multiLegSells[activityID]; ok {
			return "conflict", nil, "this brokerage activity ID already identifies a multi-lot sale"
		}
		if _, ok := histIdx.dividends[activityID]; ok {
			return "conflict", nil, "this brokerage activity ID already identifies a dividend"
		}
		if _, ok := histIdx.interests[activityID]; ok {
			return "conflict", nil, "this brokerage activity ID already identifies an interest credit"
		}
		if orig, ok := histIdx.openingLots[activityID]; ok {
			expectedLot := BrokerageLot{ID: activityID, Acquired: r.date, AcquisitionType: r.acquisitionType}
			expectedLot.SetQuantity(r.shares)
			if orig.Symbol == r.symbol && orig.Lot.normalizedPurchase().equal(expectedLot.normalizedPurchase()) && orig.CostBasis != nil && *orig.CostBasis == r.costBasis {
				return "duplicate", nil, ""
			}
			return "conflict", nil, "this opening lot ID already has different terms"
		}
		if histIdx.seenLots[activityID] {
			return "conflict", nil, "this lot ID already exists in account history"
		}

	case "buy":
		if exec, ok := histIdx.executions[activityID]; ok {
			expected := BrokerageTrade{ID: activityID, Date: r.date, Side: "buy", Symbol: r.symbol, Price: r.price, Commission: r.commission}
			expected.SetQuantity(r.shares)
			if exec.Trade == expected {
				return "duplicate", nil, ""
			}
			return "conflict", nil, "this brokerage activity ID already has different terms"
		}
		if histIdx.usedIDs[activityID] || histIdx.seenLots[activityID] {
			return "conflict", nil, "this brokerage activity ID already has different terms"
		}

	case "sell":
		if exec, ok := histIdx.executions[activityID]; ok {
			if exec.Trade.Side == "sell" && exec.Trade.Date == r.date && exec.Trade.Symbol == r.symbol && exec.Trade.Quantity() == r.shares && exec.Trade.Price == r.price && exec.Trade.Commission == r.commission {
				if len(selections) == 0 || (len(selections) == 1 && selections[0].LotID == exec.Trade.LotID && selections[0].Shares == exec.Trade.Quantity()) {
					return "duplicate", []BrokerageLotRelief{lotReliefFromExecution(exec)}, ""
				}
			}
			return "conflict", nil, "this brokerage activity ID already has different terms"
		}
		if legs, ok := histIdx.multiLegSells[activityID]; ok {
			if matchesStoredMultiLegSell(legs, r, selections) {
				out := make([]BrokerageLotRelief, len(legs))
				for i, leg := range legs {
					out[i] = lotReliefFromExecution(leg)
				}
				return "duplicate", out, ""
			}
			return "conflict", nil, "this brokerage activity ID already has different terms"
		}
		if histIdx.usedIDs[activityID] || histIdx.seenLots[activityID] {
			return "conflict", nil, "this brokerage activity ID already has different terms"
		}

	case "dividend", "drip":
		if div, ok := histIdx.dividends[activityID]; ok {
			expected := BrokerageDividend{ID: activityID, Date: r.date, Symbol: r.symbol, Amount: r.amount, TaxCharacter: r.taxCharacter}
			if r.kind == "drip" {
				reinv := &BrokerageReinvestment{Price: r.price, Commission: r.commission}
				reinv.SetQuantity(r.shares)
				expected.Reinvestment = reinv
			}
			if reflect.DeepEqual(div.Dividend, expected) {
				return "duplicate", nil, ""
			}
			return "conflict", nil, "this brokerage activity ID already has different terms"
		}
		if histIdx.usedIDs[activityID] || (r.kind == "drip" && histIdx.seenLots[activityID]) {
			return "conflict", nil, "this brokerage activity ID already has different terms"
		}

	case "interest":
		if intr, ok := histIdx.interests[activityID]; ok {
			expected := BrokerageInterest{ID: activityID, Date: r.date, Amount: r.amount}
			if intr.Interest == expected {
				return "duplicate", nil, ""
			}
			return "conflict", nil, "this brokerage activity ID already has different terms"
		}
		if histIdx.usedIDs[activityID] {
			return "conflict", nil, "this brokerage activity ID already has different terms"
		}
	}
	return "", nil, ""
}

// PreviewBrokerageStatement parses and validates a brokerage statement in a
// read-only transaction, resolving duplicates, IRC section 1012 tax-lot relief,
// missing-reference reviews, and unsupported-row exclusions without writing.
func (h *Household) PreviewBrokerageStatement(ctx context.Context, q BrokerageStatementRequest) (BrokerageStatementResult, error) {
	if q.StandingAuth != nil {
		if err := q.StandingAuth.Validate(); err != nil {
			return BrokerageStatementResult{}, err
		}
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (BrokerageStatementResult, error) {
		report, _, _, err := reviewBrokerageStatement(tx, q)
		return report, err
	})
}

// ImportBrokerageStatement applies all new brokerage activities from a reviewed
// statement inside one atomic household.Store.Update transaction. Any error or
// unresolved row rolls back the entire batch with zero partial revisions written.
func (h *Household) ImportBrokerageStatement(ctx context.Context, q BrokerageStatementRequest) (BrokerageStatementResult, error) {
	usingStandingAuth, evalNow, err := prepareStandingAuthOp(h, q.StandingAuth)
	if err != nil {
		return BrokerageStatementResult{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (BrokerageStatementResult, error) {
		var (
			clock     resolvedStandingAuthClock
			preDigest string
		)
		if usingStandingAuth {
			clock, err = resolveStandingAuthClockTx(tx, evalNow)
			if err != nil {
				return BrokerageStatementResult{}, err
			}
			preState, stateErr := stateSummaryTx(tx)
			if stateErr != nil {
				return BrokerageStatementResult{}, stateErr
			}
			preDigest = preState.Digest
		}

		report, planned, pendingRefs, err := reviewBrokerageStatement(tx, q)
		if err != nil {
			return BrokerageStatementResult{}, err
		}
		if !report.Ready {
			return BrokerageStatementResult{}, contractjson.Invalid(errors.New("brokerage statement has unresolved rows; preview before importing"))
		}
		current, err := readInvestmentAccount(tx, q.Account)
		if err != nil {
			return BrokerageStatementResult{}, err
		}
		if current.Account.Archived {
			return BrokerageStatementResult{}, contractjson.At("account", fmt.Errorf("investment account %q is archived and cannot import statements", q.Account))
		}

		var (
			maxEffectiveDate string
			bsAsOf           string
			preBS            MonthlyCloseBalanceSheet
			payloadAcc       absCentsAccumulator
		)
		if usingStandingAuth {
			for _, op := range planned {
				switch op.kind {
				case "opening_lot":
					if op.openingRow != nil {
						maxEffectiveDate = maxISOString(maxEffectiveDate, op.openingRow.date)
						switch {
						case op.openingRow.marketValue != nil:
							payloadAcc.addCents(op.openingRow.marketValue.Cents())
						case op.openingRow.hasCostBasis:
							payloadAcc.addCents(op.openingRow.costBasis.Cents())
						case op.openingRow.hasAmount:
							payloadAcc.addCents(op.openingRow.amount.Cents())
						}
					}
				case "buy", "sell":
					for _, trade := range op.trades {
						maxEffectiveDate = maxISOString(maxEffectiveDate, trade.Date)
						gross, valErr := shareValue(trade.Quantity(), trade.Price)
						if valErr != nil {
							payloadAcc.unknown = true
						} else {
							payloadAcc.addCents(gross.Cents())
						}
						payloadAcc.addCents(trade.Commission.Cents())
					}
				case "dividend", "drip":
					if op.dividend != nil {
						maxEffectiveDate = maxISOString(maxEffectiveDate, op.dividend.Date)
						payloadAcc.addCents(op.dividend.Amount.Cents())
						if op.dividend.Reinvestment != nil {
							payloadAcc.addCents(op.dividend.Reinvestment.Commission.Cents())
						}
					}
				case "interest":
					if op.interest != nil {
						maxEffectiveDate = maxISOString(maxEffectiveDate, op.interest.Date)
						payloadAcc.addCents(op.interest.Amount.Cents())
					}
				}
			}
			bsAsOf = maxISOString(clock.AuthEvalDate, maxEffectiveDate)
			preBS, err = householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
			if err != nil {
				return BrokerageStatementResult{}, err
			}
		}

		for _, op := range planned {
			if err := ctx.Err(); err != nil {
				return BrokerageStatementResult{}, err
			}
			switch op.kind {
			case "opening_lot":
				next, err := applyBrokerageOpeningLot(current, *op.openingRow, op.activityID)
				if err != nil {
					return BrokerageStatementResult{}, err
				}
				current, err = writeInvestmentSnapshot(tx, next, current.Revision)
				if err != nil {
					return BrokerageStatementResult{}, err
				}
			case "buy", "sell":
				for _, trade := range op.trades {
					next, err := applyBrokerageTrade(current, trade)
					if err != nil {
						return BrokerageStatementResult{}, err
					}
					current, err = writeInvestmentSnapshot(tx, next, current.Revision)
					if err != nil {
						return BrokerageStatementResult{}, err
					}
				}
			case "dividend", "drip":
				next, err := applyBrokerageDividend(current, *op.dividend)
				if err != nil {
					return BrokerageStatementResult{}, err
				}
				current, err = writeInvestmentSnapshot(tx, next, current.Revision)
				if err != nil {
					return BrokerageStatementResult{}, err
				}
			case "interest":
				next, err := applyBrokerageInterest(current, *op.interest)
				if err != nil {
					return BrokerageStatementResult{}, err
				}
				current, err = writeInvestmentSnapshot(tx, next, current.Revision)
				if err != nil {
					return BrokerageStatementResult{}, err
				}
			}
		}
		for _, ref := range pendingRefs {
			if err := saveBrokerageCSVRef(tx, q.Account, ref.token, ref.id); err != nil {
				return BrokerageStatementResult{}, err
			}
		}

		if usingStandingAuth {
			postBS, bsErr := householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
			if bsErr != nil {
				return BrokerageStatementResult{}, bsErr
			}
			acctRef, refErr := FormatSourceTargetRef(SourceTargetAccount, current.Account.ID)
			if refErr != nil {
				return BrokerageStatementResult{}, refErr
			}
			accounts := []SourceTargetRef{acctRef}
			bsDelta := computeGrossBalanceSheetDelta(preBS, postBS)
			impact := maxStandingAuthImpact(bsDelta, payloadAcc.balance())
			if len(planned) > 0 && affectedAccountsHaveUnknownBalance(preBS, postBS, accounts) {
				impact = Balance{}
			}
			idemKey := q.StandingAuth.IdempotencyKey
			if idemKey == "" {
				idemKey = standingAuthDefaultIdemKey("import-brokerage-statement", preDigest, current.Account.ID, string(q.Revision), q.Statement)
			}
			evalRes, evalErr := evaluateStandingAuthForOpTx(tx, h.standingAuthScope, &clock, standingAuthOpEvalParams{
				StandingAuth:              q.StandingAuth,
				OperationClass:            StandingAuthClassStatementIngestion,
				OperationName:             "import-brokerage-statement",
				DomainAsOf:                maxEffectiveDate,
				Domains:                   []string{"brokerage"},
				Accounts:                  accounts,
				Impact:                    &impact,
				IdempotencyKey:            idemKey,
				PreMutationSnapshotDigest: preDigest,
			})
			if evalErr != nil {
				return BrokerageStatementResult{}, evalErr
			}
			impactVal, _ := evalRes.SingleOpImpact.Value()
			if _, useErr := recordStandingAuthUsageIdempotentTx(
				tx,
				clock,
				evalRes,
				h.standingAuthScope.ActorID,
				StandingAuthClassStatementIngestion,
				"import-brokerage-statement",
				idemKey,
				impactVal,
				sourceTargetRefsToStrings(accounts),
				"",
				"",
				"",
			); useErr != nil {
				return BrokerageStatementResult{}, useErr
			}
		}

		report.Revision = current.Revision
		report.AppliedCount = len(planned)
		return report, nil
	})
}
