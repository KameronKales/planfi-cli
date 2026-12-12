package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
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
	h, err := Open(t.Context(), filepath.Join(t.TempDir(), "household.sqlite"))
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

func assertStatementInvalidInput(t *testing.T, err error, wantSubstr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at /statement (matching %q), got nil", wantSubstr)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	ptr, ok := InputPointer(err)
	if !ok || ptr != "/statement" {
		t.Fatalf("expected pointer /statement, got ok=%t ptr=%q err=%v", ok, ptr, err)
	}
	if wantSubstr != "" && !strings.Contains(err.Error(), wantSubstr) {
		t.Fatalf("expected error containing %q, got %v", wantSubstr, err)
	}
}

func assertZeroBudgetBankRows(t *testing.T, ctx context.Context, h *Household) {
	t.Helper()
	var postings, balances int
	err := h.db.View(ctx, func(tx household.Reader) error {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return err
		}
		postings = len(plan.BankPostings)
		balances = len(plan.BankLedgerBalances)
		return nil
	})
	if err != nil {
		t.Fatalf("read budget records: %v", err)
	}
	if postings != 0 || balances != 0 {
		t.Fatalf("expected zero persisted Budget bank rows, got postings=%d ledgerBalances=%d", postings, balances)
	}
}

func TestStatementOFXBoundsAndDirectiveRejection(t *testing.T) {
	ctx := t.Context()
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	baseReq := BankStatementRequest{
		BankID:      "111111111",
		AccountID:   "FICT-1001",
		Destination: "checking",
	}
	validBody := `<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>111111111</BANKID><ACCTID>FICT-1001</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>CREDIT</TRNTYPE><DTPOSTED>20240110</DTPOSTED><TRNAMT>200.00</TRNAMT><FITID>JUN-01</FITID><NAME>Fixture deposit</NAME></STMTTRN></BANKTRANLIST><LEDGERBAL><BALAMT>1200.00</BALAMT><DTASOF>20240131</DTASOF></LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`
	validSGMLBody := `<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>111111111<ACCTID>FICT-1001<ACCTTYPE>CHECKING</BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20240110<TRNAMT>200.00<FITID>JUN-01<NAME>Fixture deposit</STMTTRN></BANKTRANLIST><LEDGERBAL><BALAMT>1200.00<DTASOF>20240131</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`

	// Exact depth boundary: depth 32 (<OFX> -> <SIGNONMSGSRSV1> -> 30 nested <A>) is accepted.
	depth32 := strings.Replace(validBody, "<OFX>", "<OFX><SIGNONMSGSRSV1>"+strings.Repeat("<A>", 30)+strings.Repeat("</A>", 30)+"</SIGNONMSGSRSV1>", 1)
	req32 := baseReq
	req32.Statement = depth32
	if prev, err := h.PreviewBankStatement(ctx, req32); err != nil || !prev.Ready || len(prev.Rows) != 1 {
		t.Fatalf("expected depth 32 bank OFX to succeed, got prev=%+v err=%v", prev, err)
	}

	// Build a valid-looking 10,001-transaction BANKTRANLIST (well under 4 MiB and 200,000 nodes).
	var txFlood strings.Builder
	txFlood.WriteString(`<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>111111111</BANKID><ACCTID>FICT-1001</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST>`)
	for i := 1; i <= ofxMaxTransactions+1; i++ {
		fmt.Fprintf(&txFlood, `<STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20240116</DTPOSTED><TRNAMT>-1.00</TRNAMT><FITID>F%d</FITID><NAME>P</NAME></STMTTRN>`, i)
	}
	txFlood.WriteString(`</BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`)

	cases := []struct {
		name      string
		statement string
		wantErr   string
	}{
		{
			name:      "oversized over 4 MiB",
			statement: "<OFX>" + strings.Repeat(" ", ofxMaxBytes+1) + "</OFX>",
			wantErr:   "4 MiB",
		},
		{
			name:      "deep nesting depth 33 rejected",
			statement: strings.Replace(validBody, "<OFX>", "<OFX><SIGNONMSGSRSV1>"+strings.Repeat("<A>", 31)+strings.Repeat("</A>", 31)+"</SIGNONMSGSRSV1>", 1),
			wantErr:   "nesting depth",
		},
		{
			name:      "node bomb over 200000 nodes",
			statement: "<OFX>" + strings.Repeat("<X/>", ofxMaxXMLNodes+1) + "</OFX>",
			wantErr:   "nodes",
		},
		{
			name:      "transaction flood over 10000 STMTTRN",
			statement: txFlood.String(),
			wantErr:   "transactions",
		},
		{
			name:      "NUL byte rejected",
			statement: strings.Replace(validBody, "Fixture deposit", "Fixture\x00deposit", 1),
			wantErr:   "NUL",
		},
		{
			name:      "invalid UTF-8 rejected",
			statement: strings.Replace(validBody, "Fixture deposit", "Fixture\xffdeposit", 1),
			wantErr:   "UTF-8",
		},
		{
			name:      "DOCTYPE in bare prologue",
			statement: `<!DOCTYPE OFX [<!ENTITY x "boom">]>` + validBody,
			wantErr:   "XML directives",
		},
		{
			name:      "ENTITY in bare prologue",
			statement: `<!ENTITY x "boom">` + validBody,
			wantErr:   "XML directives",
		},
		{
			name:      "DOCTYPE after xml declaration before OFX",
			statement: `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE OFX [<!ENTITY x "boom">]>` + validBody,
			wantErr:   "XML directives",
		},
		{
			name:      "lowercase doctype after xml declaration",
			statement: `<?xml version="1.0"?><!doctype ofx>` + validBody,
			wantErr:   "XML directives",
		},
		{
			name:      "DOCTYPE after OFX processing instruction",
			statement: `<?OFX OFXHEADER="200" VERSION="220"?><!DOCTYPE OFX SYSTEM "http://example.invalid/x.dtd">` + validBody,
			wantErr:   "XML directives",
		},
		{
			name:      "DOCTYPE in OFXHEADER:100 header",
			statement: "OFXHEADER:100\nDATA:OFXSGML\n<!DOCTYPE OFX>\n\n" + validSGMLBody,
			wantErr:   "XML directives",
		},
		{
			name:      "lowercase ENTITY in OFXHEADER:100 header",
			statement: "OFXHEADER:100\nDATA:OFXSGML\n<!entity x \"boom\">\n\n" + validSGMLBody,
			wantErr:   "XML directives",
		},
		{
			name:      "DOCTYPE inside OFX XML body",
			statement: strings.Replace(validBody, "<OFX>", "<OFX><!DOCTYPE foo>", 1),
			wantErr:   "XML directives",
		},
		{
			name:      "DOCTYPE inside OFX 1.x SGML body",
			statement: "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n" + strings.Replace(validSGMLBody, "<OFX>", "<OFX><!DOCTYPE foo>", 1),
			wantErr:   "XML directives",
		},
		{
			name:      "ENTITY inside OFX body",
			statement: strings.Replace(validBody, "<OFX>", `<OFX><!ENTITY x "boom">`, 1),
			wantErr:   "XML directives",
		},
		{
			name:      "DOCTYPE after closing OFX",
			statement: validBody + `<!DOCTYPE trailing>`,
			wantErr:   "XML directives",
		},
		{
			name:      "trailing XML element after OFX",
			statement: validBody + `<EXTRA/>`,
			wantErr:   "unexpected content after OFX",
		},
		{
			name:      "trailing text after OFX",
			statement: validBody + `trailing`,
			wantErr:   "unexpected content outside OFX",
		},
		{
			name:      "trailing processing instruction after OFX",
			statement: validBody + `<?extra pi?>`,
			wantErr:   "unexpected content after OFX",
		},
		{
			name:      "unsupported OFX header",
			statement: "OFXHEADER:999\n\n" + validBody,
			wantErr:   "unsupported OFX header",
		},
		{
			name:      "unexpected element before OFX in xml prologue",
			statement: `<?xml version="1.0"?><JUNK>` + validBody,
			wantErr:   "unexpected content before OFX",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseReq
			req.Statement = tc.statement
			_, err := h.PreviewBankStatement(ctx, req)
			assertStatementInvalidInput(t, err, tc.wantErr)
			_, err = h.ImportBankStatement(ctx, req)
			assertStatementInvalidInput(t, err, tc.wantErr)
			assertZeroBudgetBankRows(t, ctx, h)
		})
	}
}

func TestStatementOFX1xAnd2xNonRoundParity(t *testing.T) {
	ctx := t.Context()
	sgmlStmt := "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n" +
		"<OFX>\n" +
		"<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20240131120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n" +
		"<BANKMSGSRSV1><STMTTRNRS><TRNUID>jan-parity<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n" +
		"<STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>111111111<ACCTID>FICT-1001<ACCTTYPE>CHECKING</BANKACCTFROM>\n" +
		"<BANKTRANLIST><DTSTART>20240101000000<DTEND>20240131120000\n" +
		"<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20240110120000<TRNAMT>200.00<FITID>JUN-01<NAME>Fixture deposit</STMTTRN>\n" +
		"<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20240116120000<TRNAMT>-75.50<FITID>JUN-02<NAME>Groceries &amp; supplies</STMTTRN>\n" +
		"</BANKTRANLIST><LEDGERBAL><BALAMT>1124.50<DTASOF>20240131120000</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n"

	xmlStmt := "\uFEFF<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
		"<?OFX OFXHEADER=\"200\" VERSION=\"220\" SECURITY=\"NONE\" OLDFILEUID=\"NONE\" NEWFILEUID=\"NONE\"?>\n" +
		"<OFX>\n" +
		"  <SIGNONMSGSRSV1><SONRS><STATUS><CODE>0</CODE><SEVERITY>INFO</SEVERITY></STATUS><DTSERVER>20240131120000.000[-5:EST]</DTSERVER><LANGUAGE>ENG</LANGUAGE></SONRS></SIGNONMSGSRSV1>\n" +
		"  <BANKMSGSRSV1><STMTTRNRS><TRNUID>jan-parity</TRNUID><STATUS><CODE>0</CODE><SEVERITY>INFO</SEVERITY></STATUS>\n" +
		"    <STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>111111111</BANKID><ACCTID>FICT-1001</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM>\n" +
		"      <BANKTRANLIST><DTSTART>20240101000000</DTSTART><DTEND>20240131120000</DTEND>\n" +
		"        <STMTTRN><TRNTYPE>CREDIT</TRNTYPE><DTPOSTED>20240110120000.000[-5:EST]</DTPOSTED><TRNAMT>200.00</TRNAMT><FITID>JUN-01</FITID><NAME>Fixture deposit</NAME></STMTTRN>\n" +
		"        <STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20240116120000.000[-5:EST]</DTPOSTED><TRNAMT>-75.50</TRNAMT><FITID>JUN-02</FITID><NAME>Groceries &amp; supplies</NAME></STMTTRN>\n" +
		"      </BANKTRANLIST><LEDGERBAL><BALAMT>1124.50</BALAMT><DTASOF>20240131120000.000[-5:EST]</DTASOF></LEDGERBAL>\n" +
		"    </STMTRS>\n" +
		"  </STMTTRNRS></BANKMSGSRSV1>\n" +
		"</OFX>\n"

	runImport := func(label, stmt string) (BankStatementResult, BudgetMonth, BankJournal) {
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("%s: WithStore: %v", label, err)
		}
		defer h.Close()
		if _, err := h.SetOpeningCash(ctx, "2024-01-01", USDFromCents(100000), ""); err != nil {
			t.Fatalf("%s: SetOpeningCash: %v", label, err)
		}
		res, err := h.ImportBankStatement(ctx, BankStatementRequest{
			BankID:      "111111111",
			AccountID:   "FICT-1001",
			Destination: "checking",
			Statement:   stmt,
		})
		if err != nil {
			t.Fatalf("%s: ImportBankStatement: %v", label, err)
		}
		month, err := h.MonthlyBudget(ctx, "2024-01")
		if err != nil {
			t.Fatalf("%s: MonthlyBudget: %v", label, err)
		}
		open := DatedCash{Date: "2024-01-01", Amount: USDFromCents(100000)}
		closeBal := USDFromCents(112450)
		journal, err := h.ExportBankJournal(ctx, BankJournalRequest{
			Destination: "checking",
			Opening:     &open,
			Through:     "2024-01-31",
			BankClose:   &closeBal,
		})
		if err != nil {
			t.Fatalf("%s: ExportBankJournal: %v", label, err)
		}
		return res, month, journal
	}

	sgmlRes, sgmlMonth, sgmlJournal := runImport("OFX-1.x", sgmlStmt)
	xmlRes, xmlMonth, xmlJournal := runImport("OFX-2.x-BOM", xmlStmt)

	for _, pair := range []struct {
		label   string
		res     BankStatementResult
		month   BudgetMonth
		journal BankJournal
	}{
		{"OFX-1.x", sgmlRes, sgmlMonth, sgmlJournal},
		{"OFX-2.x-BOM", xmlRes, xmlMonth, xmlJournal},
	} {
		// $1,000.00 - $75.50 + $200.00 = $1,124.50
		if pair.res.StatementClose == nil || pair.res.StatementClose.Amount.Cents() != 112450 || pair.res.StatementClose.Date != "2024-01-31" {
			t.Fatalf("%s: unexpected StatementClose: %+v", pair.label, pair.res.StatementClose)
		}
		if len(pair.res.Rows) != 2 || pair.res.Rows[1].Payee != "Groceries & supplies" || pair.res.Rows[1].Amount.Cents() != -7550 {
			t.Fatalf("%s: unexpected rows: %+v", pair.label, pair.res.Rows)
		}
		if closing, ok := pair.month.Closing.Value(); !ok || closing.Cents() != 112450 {
			t.Fatalf("%s: expected closing $1,124.50, got %+v", pair.label, pair.month.Closing)
		}
		if pair.month.Income.Cents() != 20000 || pair.month.Expenses.Cents() != 7550 || pair.month.NetChange.Cents() != 12450 {
			t.Fatalf("%s: unexpected monthly flows: %+v", pair.label, pair.month)
		}
		if pair.journal.PostingCount != 2 || pair.journal.Closing.Cents() != 112450 {
			t.Fatalf("%s: unexpected journal: %+v", pair.label, pair.journal)
		}
	}

	// Credit-card OFX 1.x vs OFX 2.x XML parity with non-round finance charges.
	ccSGML := "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n<OFX><CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS><CURDEF>USD<CCACCTFROM><ACCTID>CARD-1</CCACCTFROM><BANKTRANLIST>" +
		"<STMTTRN><TRNTYPE>POS<DTPOSTED>20240110<TRNAMT>-75.50<FITID>C1<NAME>Market</STMTTRN>" +
		"<STMTTRN><TRNTYPE>INT<DTPOSTED>20240115<TRNAMT>-12.34<FITID>C2<NAME>Issuer interest</STMTTRN>" +
		"</BANKTRANLIST><LEDGERBAL><BALAMT>-87.84<DTASOF>20240131</LEDGERBAL></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>"
	ccXML := "\uFEFF<?xml version=\"1.0\" encoding=\"UTF-8\"?><?OFX OFXHEADER=\"200\" VERSION=\"220\"?><OFX><CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS><CURDEF>USD</CURDEF><CCACCTFROM><ACCTID>CARD-1</ACCTID></CCACCTFROM><BANKTRANLIST>" +
		"<STMTTRN><TRNTYPE>POS</TRNTYPE><DTPOSTED>20240110</DTPOSTED><TRNAMT>-75.50</TRNAMT><FITID>C1</FITID><NAME>Market</NAME></STMTTRN>" +
		"<STMTTRN><TRNTYPE>INT</TRNTYPE><DTPOSTED>20240115</DTPOSTED><TRNAMT>-12.34</TRNAMT><FITID>C2</FITID><NAME>Issuer interest</NAME></STMTTRN>" +
		"</BANKTRANLIST><LEDGERBAL><BALAMT>-87.84</BALAMT><DTASOF>20240131</DTASOF></LEDGERBAL></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>"
	s1, err := parseStatement(ccSGML)
	if err != nil {
		t.Fatalf("parseStatement ccSGML: %v", err)
	}
	s2, err := parseStatement(ccXML)
	if err != nil {
		t.Fatalf("parseStatement ccXML: %v", err)
	}
	if !s1.creditCard || !s2.creditCard || s1.closing.Amount.Cents() != -8784 || s2.closing.Amount.Cents() != -8784 || len(s1.rows) != 2 || len(s2.rows) != 2 {
		t.Fatalf("credit card OFX 1.x/2.x mismatch: s1=%+v s2=%+v", s1, s2)
	}
}
