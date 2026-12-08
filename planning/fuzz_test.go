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
			BankID:      "fuzz-bank",
			AccountID:   "fuzz-acct",
			Destination: "checking",
			Statement:   statement,
			CSVMapping: &BankCSVMapping{
				AccountType:     "deposit",
				Currency:        "USD",
				DateFormat:      "YYYY-MM-DD",
				DateColumn:      "Date",
				PayeeColumn:     "Payee",
				ReferenceColumn: "Ref",
				AmountColumn:    "Amount",
			},
		}
		stmt, err := parseBankCSV(req)
		if err != nil {
			return
		}
		if len(stmt.rows) == 0 || len(stmt.rows) > csvMaxRows {
			t.Fatalf("unexpected row count %d", len(stmt.rows))
		}
		for _, r := range stmt.rows {
			if r.line < 2 || r.amount.Cents() == 0 || r.amount.Cents() > csvMaxAmountCents || r.amount.Cents() < -csvMaxAmountCents {
				t.Fatalf("invalid parsed row: %+v", r)
			}
			if (r.amount.Cents() < 0) != (r.kind == "DEBIT") {
				t.Fatalf("kind/sign mismatch: %+v", r)
			}
		}
	})
}

func FuzzParseBankCSVPreset(f *testing.F) {
	f.Add("Details,Posting Date,Description,Amount,Type,Balance,Check or Slip #\nDEBIT,01/20/2026,AMEX,-$80.00,ACH_DEBIT,$920.05,,\n")
	f.Add("Transaction Date,Post Date,Description,Category,Type,Amount,Memo\n01/09/2026,01/10/2026,Airline Co,Travel,Sale,\"-$1,234.56\",\n")
	f.Add("Date,Description,Card Member,Account #,Amount,Extended Details,Appears On Your Statement As,Reference,Category\n01/05/2026,Corner Market,JANE DOE,-10001,$120.07,GROCERY,CORNER MARKET,'320260050000000001',Merchandise\n")
	f.Add("Date,Description,Amount\n01/05/2026,Corner Market,$120.07\n")
	f.Add("Transaction Date,Posted Date,Card No.,Description,Category,Debit,Credit\n2026-01-12,2026-01-12,1234,City Coffee,Dining,5.75,\n")
	f.Add("")
	f.Add("\uFEFFDate,Description,Amount\r\n   \r\n01/05/2026,\"Quoted, Shop\",($10.00)\r\n")
	f.Fuzz(func(t *testing.T, statement string) {
		detected, detectErr := DetectBankCSVPreset(statement)
		for _, preset := range []string{"auto", "chase-checking", "chase-card", "amex-card", "capital-one-card"} {
			req := BankStatementRequest{
				BankID:      "fuzz-bank",
				AccountID:   "fuzz-acct",
				Destination: "fuzz-dest",
				CSVPreset:   preset,
				Statement:   statement,
			}
			stmt, err := req.parse()
			if err != nil {
				continue
			}
			if stmt.csvPreset == "" || stmt.csvPreset == "auto" || stmt.csvMapping == nil {
				t.Fatalf("preset %q produced invalid metadata: preset=%q mapping=%v", preset, stmt.csvPreset, stmt.csvMapping)
			}
			if preset == "auto" && (detectErr != nil || detected != stmt.csvPreset) {
				t.Fatalf("auto preset mismatch: DetectBankCSVPreset=(%q,%v), parse=%q", detected, detectErr, stmt.csvPreset)
			}
			if len(stmt.rows) == 0 || len(stmt.rows) > csvMaxRows {
				t.Fatalf("preset %q unexpected row count %d", preset, len(stmt.rows))
			}
			for _, r := range stmt.rows {
				if r.line < 2 || r.amount.Cents() == 0 || r.amount.Cents() > csvMaxAmountCents || r.amount.Cents() < -csvMaxAmountCents {
					t.Fatalf("preset %q invalid row: %+v", preset, r)
				}
				if (r.amount.Cents() < 0) != (r.kind == "DEBIT") {
					t.Fatalf("preset %q kind/sign mismatch: %+v", preset, r)
				}
			}
		}
	})
}

func FuzzParseCurrencyCSVAmount(f *testing.F) {
	for _, seed := range []string{
		"$1,234.56", "-$1,234.56", "$-1,234.56", "($1,234.56)", "(1234.56)",
		"+$50.00", "$+50.00", "$0.00", "0", "$100,000,000.00", "-$100,000,000.00",
		"$100,000,000.01", "10,07", "$10,07", "1,23.45", "$10.075", "(-$10.00)",
		"-(10.00)", "(+10.00)", "$$10.00", "$ 10.00", "1e2", "+-10.00", "", "  ",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		for _, signed := range []bool{true, false} {
			v, err := parseCurrencyCSVAmount(raw, signed)
			if err != nil {
				continue
			}
			if v.Cents() > csvMaxAmountCents || v.Cents() < -csvMaxAmountCents {
				t.Fatalf("parseCurrencyCSVAmount(%q, %t) out of range: %d", raw, signed, v.Cents())
			}
			if !signed && v.Cents() < 0 {
				t.Fatalf("parseCurrencyCSVAmount(%q, false) returned negative %d", raw, v.Cents())
			}
			rt, err := parseCurrencyCSVAmount(v.String(), signed)
			if err != nil || rt.Cents() != v.Cents() {
				t.Fatalf("parseCurrencyCSVAmount(%q, %t) round-trip %q failed: %v (%d != %d)", raw, signed, v.String(), err, rt.Cents(), v.Cents())
			}
			p, err := ParseUSD(v.String())
			if err != nil || p.Cents() != v.Cents() {
				t.Fatalf("ParseUSD(%q) mismatch: %v (%d != %d)", v.String(), err, p.Cents(), v.Cents())
			}
		}
	})
}

func FuzzParseBrokerageCSV(f *testing.F) {
	f.Add("Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref\n2024-06-15,opening_lot,VTI,10,$200.00,$0.00,,\"$2,000.00\",,lot-1\n2026-01-10,buy,VTI,5.5,$240.10,$1.07,\"($1,321.62)\",,,buy-1\n2026-02-01,dividend,VTI,,,,$42.15,,qualified,div-1\n2026-02-15,drip,VTI,0.25,$250.00,$0.00,$62.50,,qualified,drip-1\n2026-02-28,interest,,,,,$10.07,,,int-1\n2026-03-10,sell,VTI,12,$260.00,$1.20,\"$3,118.80\",,,sell-1\n")
	f.Add("Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref\n2026-01-05,buy,SPAXX,100,1.00,0.00,-100.00,,,,swp-1\n")
	f.Add("Date,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref\n")
	f.Add("")
	f.Add("\uFEFFDate,Action,Symbol,Shares,Price,Commission,Amount,CostBasis,TaxChar,Ref\r\n2026-01-05,\"Unclosed")
	f.Fuzz(func(t *testing.T, statement string) {
		for _, tc := range []struct {
			format string
			policy string
		}{
			{"plain", ""},
			{"currency", "review_missing"},
		} {
			m := BrokerageCSVMapping{
				Currency:           "USD",
				DateFormat:         "YYYY-MM-DD",
				DateColumn:         "Date",
				ActionColumn:       "Action",
				SymbolColumn:       "Symbol",
				SharesColumn:       "Shares",
				PriceColumn:        "Price",
				CommissionColumn:   "Commission",
				AmountColumn:       "Amount",
				CostBasisColumn:    "CostBasis",
				TaxCharacterColumn: "TaxChar",
				ReferenceColumn:    "Ref",
				ReferencePolicy:    tc.policy,
				AmountFormat:       tc.format,
			}
			rows, err := parseBrokerageCSV(statement, m)
			if err != nil {
				continue
			}
			if len(rows) == 0 || len(rows) > csvMaxRows {
				t.Fatalf("unexpected brokerage CSV row count %d", len(rows))
			}
			for _, r := range rows {
				if r.line < 2 || len(r.date) != 10 {
					t.Fatalf("invalid parsed brokerage row: %+v", r)
				}
				if r.unsupportedReason != "" {
					continue
				}
				switch r.kind {
				case "buy", "sell", "drip":
					if !r.hasShares || r.shares.cmp(ShareQuantity{}) <= 0 || !r.hasPrice || r.price.Cents() <= 0 {
						t.Fatalf("invalid %s row: %+v", r.kind, r)
					}
				case "opening_lot":
					if !r.hasShares || r.shares.cmp(ShareQuantity{}) <= 0 || !r.hasCostBasis || r.costBasis.Cents() < 0 {
						t.Fatalf("invalid opening_lot row: %+v", r)
					}
				case "dividend", "interest":
					if !r.hasAmount || r.amount.Cents() <= 0 {
						t.Fatalf("invalid %s row: %+v", r.kind, r)
					}
				}
			}
		}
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
