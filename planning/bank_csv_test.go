package planning

import (
	"strings"
	"testing"
)

func csvRequest() BankStatementRequest {
	return BankStatementRequest{BankID: "bank", AccountID: "0001", Destination: "checking", CSVMapping: &BankCSVMapping{Currency: "USD", DateFormat: "MM/DD/YYYY", ReferenceColumn: "Ref", DateColumn: "Date", PayeeColumn: "Payee", DebitColumn: "Debit", CreditColumn: "Credit"}, Statement: "Date,Payee,Debit,Credit,Ref\r\n06/07/2026,\"A, B\",3.50,,R1\r\n06/07/2026,Refund,0,1.25,R2\r\n"}
}

func TestBankCSVShapes(t *testing.T) {
	for _, format := range []struct{ layout, date string }{{"MM/DD/YYYY", "2026-06-07"}, {"DD/MM/YYYY", "2026-07-06"}} {
		q := csvRequest()
		q.CSVMapping.DateFormat = format.layout
		q.Statement = "\uFEFF" + q.Statement
		s, err := q.parse()
		if err != nil || s.rows[0].date != format.date || s.rows[0].name != "A, B" || s.rows[0].amount.Cents() != -350 || s.rows[1].amount.Cents() != 125 || s.rows[1].line != 3 {
			t.Fatal(s, err)
		}
	}
}

func TestBankCSVRejectsAmbiguity(t *testing.T) {
	for _, tc := range []struct {
		name, from, to, match string
		apply                 func(*BankStatementRequest)
	}{
		{"unsupported account", "", "", "accountType", func(q *BankStatementRequest) { q.CSVMapping.AccountType = "credit" }},
		{"invalid calendar date", "06/07/2026,Refund", "02/29/2025,Refund", "line 3", nil},
		{"bad precision", "1.25,R2", "1.255,R2", "line 3", nil},
		{"both directions", "0,1.25", "1,1.25", "exactly one", nil},
		{"zero", "0,1.25", "0,0", "exactly one", nil},
		{"negative split", "0,1.25", "0,-1.25", "line 3", nil},
		{"currency symbol", "0,1.25", "0,$1.25", "line 3", nil},
		{"exponent", "0,1.25", "0,1e2", "line 3", nil},
		{"too large", "0,1.25", "0,100000000.01", "line 3", nil},
		{"empty reference", ",R2", ",", "line 3", nil},
		{"duplicate reference", ",R2", ",R1", "also appears on line 2", nil},
		{"ragged row", "1.25,R2", "1.25", "line 3", nil},
		{"malformed quote", "Refund", "Refund\"", "line 3", nil},
		{"duplicate header", "Credit,Ref", "Debit,Ref", "duplicated", nil},
		{"uncertain currency", "", "", "USD", func(q *BankStatementRequest) { q.CSVMapping.Currency = "CAD" }},
		{"missing account", "", "", "accountId", func(q *BankStatementRequest) { q.AccountID = "" }},
		{"no IDs", "", "", "stable reference", func(q *BankStatementRequest) { q.CSVMapping.ReferenceColumn = "" }},
		{"same mapped column", "", "", "more than once", func(q *BankStatementRequest) { q.CSVMapping.CreditColumn = "Debit" }},
		{"signed and debit", "", "", "one signed", func(q *BankStatementRequest) { q.CSVMapping.AmountColumn = "Credit" }},
		{"no date convention", "", "", "dateFormat", func(q *BankStatementRequest) { q.CSVMapping.DateFormat = "" }},
		{"unexpected header", "", "", "missing", func(q *BankStatementRequest) { q.CSVMapping.PayeeColumn = "Memo" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := csvRequest()
			if tc.apply != nil {
				tc.apply(&q)
			} else {
				q.Statement = strings.Replace(q.Statement, tc.from, tc.to, 1)
			}
			if _, err := q.parse(); err == nil || !strings.Contains(err.Error(), tc.match) {
				t.Fatalf("wanted %q, got %v", tc.match, err)
			}
		})
	}
}
