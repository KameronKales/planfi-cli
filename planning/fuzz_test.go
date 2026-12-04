package planning

import (
	"encoding/json"
	"testing"
)

func FuzzParseUSD(f *testing.F) {
	for _, seed := range []string{
		"0", "0.00", "-0.00", "10.07", "-200.07", "92233720368547758.07",
		"92233720368547758.08", "-92233720368547758.08", "10.007", "1e2", "", " 10.00",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		v, err := ParseUSD(raw)
		if err != nil {
			return
		}
		roundTrip, err := ParseUSD(v.String())
		if err != nil {
			t.Fatalf("ParseUSD(%q) -> %q failed round-trip: %v", raw, v.String(), err)
		}
		if roundTrip.Cents() != v.Cents() {
			t.Fatalf("ParseUSD(%q) round-trip mismatch: %d != %d", raw, roundTrip.Cents(), v.Cents())
		}
	})
}

func FuzzParseUnitPrice(f *testing.F) {
	for _, seed := range []string{
		"0", "0.00", "42.125", "15.0625", "-1.25", "1e5", "", "42.", ".5", "1,000.00",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		v, err := ParseUnitPrice(raw)
		if err != nil {
			return
		}
		if _, err := ParseUnitPrice(v.String()); err != nil {
			t.Fatalf("ParseUnitPrice(%q) -> %q failed round-trip: %v", raw, v.String(), err)
		}
	})
}

func FuzzParseOFXStatement(f *testing.F) {
	f.Add("<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>123<ACCTID>456</BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260105<TRNAMT>-10.07<FITID>1<NAME>Coffee</STMTTRN></BANKTRANLIST><LEDGERBAL><BALAMT>100.00<DTASOF>20260131</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>")
	f.Add("")
	f.Add("<OFX></OFX>")
	f.Add("<OFX><A><B><C>text")
	f.Fuzz(func(t *testing.T, raw string) {
		_, _ = parseStatement(raw)
	})
}

func FuzzParseBankCSV(f *testing.F) {
	f.Add("Date,Payee,Ref,Amount\n2026-01-05,Coffee,ref-1,-10.07\n")
	f.Add("Date,Payee,Ref,Amount\n")
	f.Add("")
	f.Add("Date,Payee,Ref,Amount\n2026-01-05,\"Unclosed quote")
	f.Fuzz(func(t *testing.T, statement string) {
		req := BankStatementRequest{
			Statement: statement,
			CSVMapping: &BankCSVMapping{
				AccountType:     "deposit",
				Currency:        "USD",
				DateFormat:      "2006-01-02",
				DateColumn:      "Date",
				PayeeColumn:     "Payee",
				ReferenceColumn: "Ref",
				AmountColumn:    "Amount",
			},
		}
		_, _ = parseBankCSV(req)
	})
}

func FuzzPlanUnmarshalJSON(f *testing.F) {
	f.Add([]byte(`{"age":40,"retirementAge":65,"lifeExpectancy":90,"years":30,"desiredAnnualSpend":{"currency":"USD","amount":"36000.00"},"safeWithdrawalRate":0.04,"inflationRate":0.02,"stocks":{"initialValue":{"currency":"USD","amount":"25000.00"},"monthlyContribution":{"currency":"USD","amount":"300.00"},"annualAppreciationRate":0.05}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"stocks":{"initialValue":25000}}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var p Plan
		_ = json.Unmarshal(raw, &p)
	})
}
