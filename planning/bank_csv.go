package planning

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BankCSVMapping identifies columns of a comma-delimited USD bank or credit-card
// export. References must be stable across overlapping CSV and OFX statements.
type BankCSVMapping struct {
	RunningBalance *BankCSVRunningBalance `json:"runningBalance,omitempty"`
	// AccountType is "credit-card" for an issuer export. "deposit" and an omitted value select checking or savings.
	AccountType     string `json:"accountType,omitempty"`
	Currency        string `json:"currency"`
	DateFormat      string `json:"dateFormat"`
	DateColumn      string `json:"dateColumn"`
	PayeeColumn     string `json:"payeeColumn"`
	ReferenceColumn string `json:"referenceColumn,omitempty"`
	ReferencePolicy string `json:"referencePolicy,omitempty"`
	AmountColumn    string `json:"amountColumn,omitempty"`
	DebitColumn     string `json:"debitColumn,omitempty"`
	CreditColumn    string `json:"creditColumn,omitempty"`
}

// BankCSVRunningBalance checks each observed deposit-account balance after posting.
type BankCSVRunningBalance struct {
	Column  string `json:"column"`
	Opening *USD   `json:"opening"`
	// Order defaults to oldest_first. Use newest_first when the bank reverses its posting order.
	Order string `json:"order,omitempty"`
}

func (b *BankCSVRunningBalance) UnmarshalJSON(raw []byte) error {
	type wire BankCSVRunningBalance
	return contractjson.Object(raw, (*wire)(b))
}

func (m *BankCSVMapping) UnmarshalJSON(data []byte) error {
	type wire BankCSVMapping
	decoded := wire{AccountType: "deposit"}
	if err := contractjson.Object(data, &decoded); err != nil {
		return err
	}
	if decoded.AccountType == "" {
		return errors.New("csvMapping.accountType must be deposit or credit-card when supplied")
	}
	*m = BankCSVMapping(decoded)
	return nil
}

// CSV carries only a direction. Compare it to the more specific deposit OFX code when both formats occur.
func (r bankTransaction) matchesKind(stored string, storedCSV bool) bool {
	return r.kind == stored || (r.line != 0 && r.kind == "DEBIT" && stored == "PAYMENT") ||
		(storedCSV && stored == "DEBIT" && r.kind == "PAYMENT" && r.amount.cents < 0)
}

func (r bankTransaction) matchesPostingKind(old budget.BankPosting) bool {
	if old.BankKind == "" {
		return r.kind != "XFER"
	}
	if !old.CreditCard {
		return r.matchesKind(old.BankKind, old.FromCSV)
	}
	if r.kind == old.BankKind {
		return true
	}
	csvKind, ofxKind := r.kind, old.BankKind
	if r.line == 0 {
		if !old.FromCSV {
			return false
		}
		csvKind, ofxKind = old.BankKind, r.kind
	}
	// An issuer's PAYMENT credit can match only a confirmed card payment, never a refund.
	return csvKind == "DEBIT" && (ofxKind == "POS" || cardFinanceCharge(ofxKind)) || csvKind == "CREDIT" && ofxKind == "PAYMENT" && old.CardPayment
}

func (q BankStatementRequest) parse() (depositStatement, error) {
	if q.CSVMapping == nil {
		return parseStatement(q.Statement)
	}
	return parseBankCSV(q)
}

type csvColumns struct {
	date, payee, reference, signed, debit, credit, balance int
	dateLayout                                             string
}

// Resolve every mapped header once. Duplicate header names and reusing a single
// column for two meanings would make the transaction interpretation ambiguous.
func (m BankCSVMapping) resolve(header []string) (csvColumns, error) {
	var c csvColumns
	c.signed = -1
	if m.Currency != "USD" {
		return c, errors.New("csvMapping.currency must explicitly be USD")
	}
	c.dateLayout = map[string]string{"YYYY-MM-DD": time.DateOnly, "MM/DD/YYYY": "01/02/2006", "DD/MM/YYYY": "02/01/2006"}[m.DateFormat]
	if c.dateLayout == "" {
		return c, errors.New("csvMapping.dateFormat must be YYYY-MM-DD, MM/DD/YYYY or DD/MM/YYYY")
	}
	if m.ReferencePolicy != "" && m.ReferencePolicy != "review_missing" {
		return c, errors.New("csvMapping.referencePolicy must be review_missing when supplied")
	}
	if m.ReferenceColumn == "" && m.ReferencePolicy == "" {
		return c, errors.New("csvMapping.referenceColumn is required: supply a stable reference per transaction; date, payee and amount cannot identify repeated purchases")
	}
	byName := make(map[string]int, len(header))
	for i, name := range header {
		if _, exists := byName[name]; exists || strings.TrimSpace(name) == "" {
			return c, fmt.Errorf("CSV header column %d is empty or duplicated: %q", i+1, name)
		}
		byName[name] = i
	}
	type field struct {
		name  string
		index *int
	}
	fields := []field{{m.DateColumn, &c.date}, {m.PayeeColumn, &c.payee}}
	c.reference = -1
	if m.ReferenceColumn != "" {
		fields = append(fields, field{m.ReferenceColumn, &c.reference})
	}
	switch {
	case m.AmountColumn != "" && m.DebitColumn == "" && m.CreditColumn == "":
		fields = append(fields, field{m.AmountColumn, &c.signed})
	case m.AmountColumn == "" && m.DebitColumn != "" && m.CreditColumn != "":
		fields = append(fields, field{m.DebitColumn, &c.debit}, field{m.CreditColumn, &c.credit})
	default:
		return c, errors.New("csvMapping needs one signed amountColumn or both debitColumn and creditColumn")
	}
	if b := m.RunningBalance; b != nil {
		if m.AccountType == "credit-card" || b.Column == "" || b.Opening == nil {
			return c, errors.New("csvMapping.runningBalance requires a deposit account, a balance column and the opening USD balance before the earliest row")
		}
		if b.Order != "" && b.Order != "oldest_first" && b.Order != "newest_first" {
			return c, errors.New("csvMapping.runningBalance.order must be oldest_first or newest_first")
		}
		fields = append(fields, field{b.Column, &c.balance})
	}
	for _, f := range fields {
		i, ok := byName[f.name]
		if !ok {
			return c, fmt.Errorf("CSV mapping header %q is missing or mapped more than once", f.name)
		}
		*f.index = i
		delete(byName, f.name)
	}
	return c, nil
}

func csvDollar(raw string, signed bool) (USD, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" && !signed {
		return USD{}, nil
	}
	if strings.HasPrefix(raw, "+") {
		raw = raw[1:]
		if strings.HasPrefix(raw, "-") {
			return USD{}, errors.New("invalid USD sign")
		}
	}
	m, err := ParseUSD(raw)
	if err != nil {
		return USD{}, err
	}
	if (!signed && strings.HasPrefix(raw, "-")) || m.cents > 10000000000 || m.cents < -10000000000 {
		return USD{}, errors.New("unsupported USD amount or debit/credit sign")
	}
	return m, nil
}

func (c csvColumns) amount(row []string) (USD, error) {
	if c.signed >= 0 {
		m, err := csvDollar(row[c.signed], true)
		if err == nil && m.cents == 0 {
			err = errors.New("posted amount must be nonzero")
		}
		return m, err
	}
	debit, err := csvDollar(row[c.debit], false)
	if err != nil {
		return USD{}, fmt.Errorf("debit: %w", err)
	}
	credit, err := csvDollar(row[c.credit], false)
	if err != nil {
		return USD{}, fmt.Errorf("credit: %w", err)
	}
	if (debit.cents == 0) == (credit.cents == 0) {
		return USD{}, errors.New("exactly one of debit and credit must be positive; leave the other blank or zero")
	}
	return USDFromCents(credit.cents - debit.cents), nil
}

func parseBankCSV(q BankStatementRequest) (depositStatement, error) {
	out := depositStatement{bank: q.BankID, account: q.AccountID}
	switch q.CSVMapping.AccountType {
	case "", "deposit":
	case "credit-card":
		out.creditCard = true
	default:
		return out, errors.New("csvMapping.accountType must be deposit or credit-card")
	}
	if strings.TrimSpace(q.AccountID) == "" || strings.TrimSpace(q.BankID) == "" || strings.ContainsRune(q.BankID+q.AccountID, 0) {
		return out, errors.New("CSV requires bankId and accountId for the bank or card account")
	}
	if len(q.Statement) > 4<<20 {
		return out, errors.New("statement exceeds 4 MiB")
	}
	if !utf8.ValidString(q.Statement) || strings.ContainsRune(q.Statement, 0) {
		return out, errors.New("CSV must contain UTF-8 text without NUL characters")
	}
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(q.Statement, "\uFEFF")))
	header, err := reader.Read()
	if err != nil {
		return out, fmt.Errorf("CSV header: %w", err)
	}
	columns, err := q.CSVMapping.resolve(header)
	if err != nil {
		return out, err
	}
	var observed []USD
	seen := map[string]int{}
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return out, fmt.Errorf("CSV: %w", err)
		}
		line, _ := reader.FieldPos(0)
		id := ""
		if columns.reference >= 0 {
			id = strings.TrimSpace(record[columns.reference])
		}
		if id == "" && q.CSVMapping.ReferencePolicy != "review_missing" {
			return out, fmt.Errorf("CSV line %d: missing stable reference; supply the same ID on every export of this transaction", line)
		}
		if first, ok := seen[id]; id != "" && ok {
			return out, fmt.Errorf("CSV line %d: reference %q also appears on line %d; resolve the duplicate before importing", line, id, first)
		}
		seen[id] = line
		date, err := time.Parse(columns.dateLayout, strings.TrimSpace(record[columns.date]))
		if err != nil || date.Year() < 1900 || date.Year() > 2199 {
			return out, fmt.Errorf("CSV line %d: invalid date %q for %s", line, record[columns.date], q.CSVMapping.DateFormat)
		}
		name := strings.TrimSpace(record[columns.payee])
		if name == "" || len(name) > 160 {
			return out, fmt.Errorf("CSV line %d: supply a payee of 1–160 bytes", line)
		}
		amount, err := columns.amount(record)
		if err != nil {
			return out, fmt.Errorf("CSV line %d: %w", line, err)
		}
		if q.CSVMapping.RunningBalance != nil {
			balance, err := ParseUSD(strings.TrimPrefix(strings.TrimSpace(record[columns.balance]), "+"))
			if err != nil || strings.HasPrefix(strings.TrimSpace(record[columns.balance]), "+-") {
				return out, fmt.Errorf("CSV line %d: invalid running USD balance %q", line, record[columns.balance])
			}
			observed = append(observed, balance)
		}
		kind := "CREDIT"
		if amount.cents < 0 {
			kind = "DEBIT"
		}
		out.rows = append(out.rows, bankTransaction{id: id, date: date.Format(time.DateOnly), name: name, kind: kind, amount: amount, line: line})
	}
	if len(out.rows) == 0 {
		return out, errors.New("CSV requires at least one posted transaction")
	}
	if b := q.CSVMapping.RunningBalance; b != nil {
		return out, b.check(out.rows, observed)
	}
	return out, nil
}

func (b BankCSVRunningBalance) check(rows []bankTransaction, observed []USD) error {
	total := *b.Opening
	previous := ""
	for n := range rows {
		i := n
		if b.Order == "newest_first" {
			i = len(rows) - 1 - n
		}
		row := rows[i]
		if row.date < previous {
			return fmt.Errorf("CSV line %d: date %s conflicts with the mapped posting order", row.line, row.date)
		}
		previous = row.date
		var err error
		total, err = addMoney(total, row.amount)
		if err != nil {
			return fmt.Errorf("CSV line %d: running balance: %w", row.line, err)
		}
		if total != observed[i] {
			return fmt.Errorf("CSV line %d: running balance mismatch: calculated %s USD, statement %s USD", row.line, total, observed[i])
		}
	}
	return nil
}
