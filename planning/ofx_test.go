package planning

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestStatementFormatsAndOverlap(t *testing.T) {
	requireSQLite(t)
	data, err := os.ReadFile("../examples/bank-statement.json")
	if err != nil {
		t.Fatal(err)
	}
	var q BankStatementRequest
	if err = json.Unmarshal(data, &q); err != nil {
		t.Fatal(err)
	}
	h, err := Open(t.Context(), t.TempDir()+"/household.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	original := q.Statement
	// An XML QFX export with explicit end tags, a time zone and an escaped name.
	xml := closeLeaves(original[strings.Index(original, "<OFX>"):])
	q.Statement = strings.ReplaceAll(xml, "Fixture debit", "Groceries &amp; supplies")
	q.Statement = strings.ReplaceAll(q.Statement, "20240116120000", "20240116120000.000[-5:EST]")
	r, err := h.ImportBankStatement(t.Context(), q)
	if err != nil || r.Rows[1].Payee != "Groceries & supplies" || r.Rows[1].Date != "2024-01-16" {
		t.Fatal(r, err)
	}
	q.Statement = strings.ReplaceAll(q.Statement, "JUN-02", "NEXT-02")
	r, err = h.ImportBankStatement(t.Context(), q)
	if err != nil || r.Rows[0].Status != "duplicate" || r.Rows[1].Status != "new" {
		t.Fatal(r, err)
	}
	for _, bad := range []string{strings.Replace(original, "<CURDEF>USD", "<CURDEF>CAD", 1), strings.Replace(original, "20240116", "20240230", 1), strings.Replace(original, "<TRNTYPE>DEBIT", "<TRNTYPE>XFER", 1), strings.Replace(original, "</STMTTRN>", "", 1), strings.Replace(original, "<FITID>JUN-02", "<OTHER>JUN-02", 1)} {
		q.Statement = bad
		if _, err := h.ImportBankStatement(t.Context(), q); err == nil {
			t.Fatal("accepted unsupported statement")
		}
	}
}
