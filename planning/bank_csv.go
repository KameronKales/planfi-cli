package planning

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// BankCSVMapping identifies columns of a comma-delimited USD deposit-account
// export. References must be stable across overlapping CSV and OFX statements.
type BankCSVMapping struct {
	Currency        string `json:"currency"`
	DateFormat      string `json:"dateFormat"`
	DateColumn      string `json:"dateColumn"`
	PayeeColumn     string `json:"payeeColumn"`
	ReferenceColumn string `json:"referenceColumn"`
	AmountColumn    string `json:"amountColumn,omitempty"`
	DebitColumn     string `json:"debitColumn,omitempty"`
	CreditColumn    string `json:"creditColumn,omitempty"`
}

// A deposit CSV only supplies direction. A negative ordinary CSV row can
// correspond to a bank DEBIT or PAYMENT, but never to an unidentified XFER.
// Two typed OFX records retain their original, stricter kind comparison.
func (r bankTransaction) matchesKind(stored string, storedCSV bool) bool {
	return r.kind == stored || (r.line != 0 && r.kind == "DEBIT" && stored == "PAYMENT") ||
		(storedCSV && stored == "DEBIT" && r.kind == "PAYMENT" && r.amount.cents < 0)
}

func (q BankStatementRequest) parse() (depositStatement, error) {
	if q.CSVMapping == nil {
		return parseStatement(q.Statement)
	}
	return parseBankCSV(q)
}

type csvColumns struct {
	date, payee, reference, signed, debit, credit int
	dateLayout                                    string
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
	if m.ReferenceColumn == "" {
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
	fields := []field{{m.DateColumn, &c.date}, {m.PayeeColumn, &c.payee}, {m.ReferenceColumn, &c.reference}}
	switch {
	case m.AmountColumn != "" && m.DebitColumn == "" && m.CreditColumn == "":
		fields = append(fields, field{m.AmountColumn, &c.signed})
	case m.AmountColumn == "" && m.DebitColumn != "" && m.CreditColumn != "":
		fields = append(fields, field{m.DebitColumn, &c.debit}, field{m.CreditColumn, &c.credit})
	default:
		return c, errors.New("csvMapping needs one signed amountColumn or both debitColumn and creditColumn")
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
	if strings.TrimSpace(q.AccountID) == "" || strings.TrimSpace(q.BankID) == "" || strings.ContainsRune(q.BankID+q.AccountID, 0) {
		return out, errors.New("CSV requires bankId and accountId for the deposit account")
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
		id := strings.TrimSpace(record[columns.reference])
		if id == "" {
			return out, fmt.Errorf("CSV line %d: missing stable reference; supply the same ID on every export of this transaction", line)
		}
		if first, ok := seen[id]; ok {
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
		kind := "CREDIT"
		if amount.cents < 0 {
			kind = "DEBIT"
		}
		out.rows = append(out.rows, bankTransaction{id: id, date: date.Format(time.DateOnly), name: name, kind: kind, amount: amount, line: line})
	}
	if len(out.rows) == 0 {
		return out, errors.New("CSV requires at least one posted transaction")
	}
	return out, nil
}
