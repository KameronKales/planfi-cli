package planning

import (
	"encoding/json"
	"errors"
	"strings"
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
	f.Add("OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>123<ACCTID>456<ACCTTYPE>CHECKING</BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260105<TRNAMT>-10.07<FITID>1<NAME>Coffee</STMTTRN></BANKTRANLIST><LEDGERBAL><BALAMT>100.00<DTASOF>20260131</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>")
	f.Add("\uFEFF<?xml version=\"1.0\" encoding=\"UTF-8\"?><?OFX OFXHEADER=\"200\" VERSION=\"220\"?><OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>123</BANKID><ACCTID>456</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20260105120000[-5:EST]</DTPOSTED><TRNAMT>-10.07</TRNAMT><FITID>1</FITID><NAME>Coffee &amp; Tea</NAME></STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>")
	f.Add(`<!DOCTYPE OFX [<!ENTITY a "b">]><OFX></OFX>`)
	f.Add(`<?xml version="1.0"?><!DOCTYPE OFX [<!ENTITY a "b">]><OFX></OFX>`)
	f.Add(`<OFX><!DOCTYPE foo></OFX>`)
	f.Add("\x00<OFX></OFX>")
	f.Add("<OFX></OFX><TRAILING/>")
	f.Add("")
	f.Add("<OFX></OFX>")
	f.Add("<OFX><A><B><C>text")
	f.Fuzz(func(t *testing.T, raw string) {
		stmt, err := parseStatement(raw)
		if err != nil {
			if ptr, ok := InputPointer(err); !errors.Is(err, ErrInvalidInput) || !ok || ptr != "/statement" {
				t.Fatalf("parseStatement error missing ErrInvalidInput /statement: err=%v ptr=%q ok=%t", err, ptr, ok)
			}
			return
		}
		if len(stmt.rows) == 0 || len(stmt.rows) > ofxMaxTransactions {
			t.Fatalf("unexpected OFX bank row count %d", len(stmt.rows))
		}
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

func FuzzParseBrokerageCSVPreset(f *testing.F) {
	f.Add("Brokerage Account History\n\nRun Date,Action,Symbol,Description,Type,Quantity,Price ($),Commission ($),Fees ($),Accrued Interest ($),Amount ($)\n01/10/2026,YOU BOUGHT VTI,VTI,VANGUARD TOTAL STOCK MKT ETF,Cash,5.5,$240.10,$1.00,$0.07,,\"-$1,321.62\"\n01/15/2026,YOU BOUGHT SPAXX,SPAXX**,MONEY MARKET,Cash,10,$1.00,$0.00,$0.00,,-$10.00\n\n\"Date downloaded 03/15/2026\"\n")
	f.Add("Account Number,Investment Name,Symbol,Shares,Share Price,Total Value,Cost Basis,Acquisition Date\n12345678,VANGUARD TOTAL STOCK MARKET ETF,VTI,10,$200.00,\"$2,000.00\",\"$2,000.00\",2024-06-15\n\nAccount Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Net Amount\n12345678,2026-01-10,Buy,VTI,5.5,$240.10,Buy VTI,$1.07,VANGUARD TOTAL STOCK MARKET ETF,\"-$1,321.62\"\n12345678,2026-01-15,Sweep in,VMFXX,100,$1.00,Sweep,$0.00,VANGUARD FEDERAL MONEY MARKET FUND,-$100.00\n")
	f.Add("Account Number,Investment Name,Symbol,Shares,Share Price,Total Value\n12345678,VTI,VTI,10,$250.00,\"$2,500.00\"\n\nAccount Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Principal Amount\n12345678,02/01/2026,Dividend,VTI,0.0,0.00,Div,$0.00,VTI,$42.15\n")
	f.Add("\"Transactions  for account Individual ...123 as of 03/15/2026\"\n\n\"Date\",\"Action\",\"Symbol\",\"Description\",\"Quantity\",\"Price\",\"Fees & Comm\",\"Amount\"\n\"01/10/2026\",\"Buy\",\"VTI\",\"VTI\",\"5.5\",\"$240.10\",\"$1.07\",\"($1,321.62)\"\n\"01/15/2026\",\"Buy\",\"SWVXX\",\"MONEY FUND\",\"10\",\"$1.00\",\"\",\"-$10.00\"\n\"Transactions Total\",\"\",\"\",\"\",\"\",\"\",\"\",\"-$1,331.62\"\n")
	f.Add("Date,Action,Symbol,Shares,Price,Amount\n2026-01-10,buy,VTI,5,200.00,-1000.00\n")
	f.Add("")
	f.Add("\uFEFF\"Transactions\"\r\n\"Date\",\"Action\",\"Unclosed")
	f.Fuzz(func(t *testing.T, statement string) {
		detected, detectErr := DetectBrokerageCSVPreset(statement)
		for _, preset := range []string{"auto", "fidelity", "vanguard", "schwab"} {
			resolved, rows, err := parseBrokerageCSVPreset(statement, preset)
			if err != nil {
				continue
			}
			if resolved == "" || resolved == "auto" {
				t.Fatalf("preset %q produced invalid resolved preset %q", preset, resolved)
			}
			if preset == "auto" && (detectErr != nil || detected != resolved) {
				t.Fatalf("auto preset mismatch: DetectBrokerageCSVPreset=(%q,%v), parse=%q", detected, detectErr, resolved)
			}
			if len(rows) == 0 || len(rows) > csvMaxRows {
				t.Fatalf("preset %q unexpected row count %d", preset, len(rows))
			}
			for _, r := range rows {
				if r.line < 2 {
					t.Fatalf("preset %q invalid line number %+v", preset, r)
				}
				if r.unsupportedReason != "" {
					if r.date != "" && len(r.date) != 10 {
						t.Fatalf("preset %q invalid unsupported row date: %+v", preset, r)
					}
					continue
				}
				if len(r.date) != 10 {
					t.Fatalf("preset %q missing ISO date on supported row: %+v", preset, r)
				}
				switch r.kind {
				case "buy", "sell", "drip":
					if !r.hasShares || r.shares.cmp(ShareQuantity{}) <= 0 || !r.hasPrice || r.price.Cents() <= 0 {
						t.Fatalf("preset %q invalid %s row: %+v", preset, r.kind, r)
					}
				case "opening_lot":
					if !r.hasShares || r.shares.cmp(ShareQuantity{}) <= 0 || !r.hasCostBasis || r.costBasis.Cents() < 0 {
						t.Fatalf("preset %q invalid opening_lot row: %+v", preset, r)
					}
				case "dividend", "interest":
					if !r.hasAmount || r.amount.Cents() <= 0 {
						t.Fatalf("preset %q invalid %s row: %+v", preset, r.kind, r)
					}
				default:
					t.Fatalf("preset %q unexpected supported kind %q", preset, r.kind)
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

func FuzzParseOFXInvestmentStatement(f *testing.F) {
	f.Add("OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n<OFX><INVSTMTMSGSRSV1><INVSTMTTRNRS><INVSTMTRS><CURDEF>USD<INVACCTFROM><BROKERID>b<ACCTID>a</INVACCTFROM><INVTRANLIST><BUYSTOCK><INVBUY><INVTRAN><FITID>b1<DTTRADE>20260110</INVTRAN><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><UNITS>5.5<UNITPRICE>240.10<COMMISSION>1.07<TOTAL>-1321.62</INVBUY><BUYTYPE>BUY</BUYSTOCK><SELLSTOCK><INVSELL><INVTRAN><FITID>s1<DTTRADE>20260310</INVTRAN><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><UNITS>-2<UNITPRICE>260.00<COMMISSION>1.20<TOTAL>518.80</INVSELL><SELLTYPE>SELL</SELLSTOCK><INCOME><INVTRAN><FITID>d1<DTTRADE>20260201</INVTRAN><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><INCOMETYPE>DIV<TOTAL>42.15</INCOME><REINVEST><INVTRAN><FITID>r1<DTTRADE>20260215</INVTRAN><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><INCOMETYPE>DIV<TOTAL>-62.50<UNITS>0.25<UNITPRICE>250.00</REINVEST></INVTRANLIST><INVPOSLIST><POSSTOCK><INVPOS><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><POSTYPE>LONG<UNITS>3.75<MKTVAL>975.00<DTPRICEASOF>20260331</INVPOS></POSSTOCK></INVPOSLIST></INVSTMTRS></INVSTMTTRNRS></INVSTMTMSGSRSV1><SECLISTMSGSRSV1><SECLIST><STOCKINFO><SECINFO><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><TICKER>VTI</SECINFO></STOCKINFO></SECLIST></SECLISTMSGSRSV1></OFX>")
	f.Add(`<?xml version="1.0" encoding="UTF-8"?><?OFX OFXHEADER="200" VERSION="220"?><OFX><INVSTMTMSGSRSV1><INVSTMTTRNRS><INVSTMTRS><CURDEF>USD</CURDEF><INVACCTFROM><BROKERID>b</BROKERID><ACCTID>a</ACCTID></INVACCTFROM><INVTRANLIST><BUYMF><INVBUY><INVTRAN><FITID>m1</FITID><DTTRADE>20260115160000[-5:EST]</DTTRADE></INVTRAN><SECID><UNIQUEID>921908109</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID><UNITS>2</UNITS><UNITPRICE>125.00</UNITPRICE><TOTAL>-250.00</TOTAL></INVBUY><BUYTYPE>BUY</BUYTYPE></BUYMF></INVTRANLIST></INVSTMTRS></INVSTMTTRNRS></INVSTMTMSGSRSV1></OFX>`)
	f.Add(`<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`)
	f.Add(`<!DOCTYPE OFX [<!ENTITY a "b">]><OFX></OFX>`)
	f.Add(`<?xml version="1.0"?><!DOCTYPE OFX [<!ENTITY a "b">]><OFX></OFX>`)
	f.Add("OFXHEADER:100\n<!DOCTYPE OFX>\n<OFX></OFX>")
	f.Add(`<OFX><!DOCTYPE foo></OFX>`)
	f.Add("\uFEFF<?xml version=\"1.0\"?><OFX></OFX>")
	f.Add("\x00<OFX></OFX>")
	f.Add(`<OFX><A><B><C>unclosed`)
	f.Add("")
	f.Fuzz(func(t *testing.T, raw string) {
		aliases := map[string]string{"921908109": "VTSAX"}
		for _, a := range []map[string]string{nil, aliases} {
			stmt, err := parseOFXInvestmentStatement(raw, a)
			if err != nil {
				continue
			}
			if len(stmt.rows) > ofxMaxTransactions {
				t.Fatalf("unexpected OFX transaction count %d", len(stmt.rows))
			}
			if len(stmt.positions) > ofxMaxPositions {
				t.Fatalf("unexpected OFX position count %d", len(stmt.positions))
			}
			for _, r := range stmt.rows {
				if r.unsupportedReason != "" {
					if r.date != "" && len(r.date) != 10 {
						t.Fatalf("invalid unsupported row date: %+v", r)
					}
					continue
				}
				if r.id == "" || len(r.date) != 10 {
					t.Fatalf("invalid supported OFX row: %+v", r)
				}
				switch r.kind {
				case "buy", "sell", "drip":
					if !r.hasShares || r.shares.cmp(ShareQuantity{}) <= 0 || !r.hasPrice || r.price.Cents() <= 0 {
						t.Fatalf("invalid OFX %s row: %+v", r.kind, r)
					}
				case "dividend", "interest":
					if !r.hasAmount || r.amount.Cents() <= 0 {
						t.Fatalf("invalid OFX %s row: %+v", r.kind, r)
					}
				default:
					t.Fatalf("unexpected supported OFX row kind %q", r.kind)
				}
			}
			for _, p := range stmt.positions {
				if p.symbol == "" {
					t.Fatalf("OFX position missing resolved symbol: %+v", p)
				}
			}
		}
	})
}

func FuzzForecastReceiptUnmarshalJSON(f *testing.F) {
	f.Add([]byte(`{"integrityDigest":"abc123","receiptVersion":6,"engineVersion":"0.1.0","taxRulesVersion":"2026","calculatedAt":"2026-01-01T00:00:00Z","scenario":"base","scenarioRevision":"1","months":12,"effectivePlan":{"age":40,"years":1},"historySource":"bundled","history":{"years":[]},"quotes":{"VTI":{"priceUsd":250.5,"source":"local"}},"rows":[]}`))
	f.Add([]byte(`{"integrityDigest":"abc123","receiptVersion":4,"engineVersion":"0.1.0","taxRulesVersion":"2026","calculatedAt":"2026-01-01T00:00:00Z","scenario":"base","scenarioRevision":1,"months":12,"effectivePlan":{"age":40,"years":1},"historySource":"bundled","history":{"years":[]},"quotes":{"VTI":{"priceUsd":250.5,"source":"local"}},"rows":[]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(``))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"receiptVersion":6,"effectivePlan":1e9999999999999,"history":null}`))
	f.Add([]byte(`{"a":` + strings.Repeat(`[`, 128) + `0` + strings.Repeat(`]`, 128) + `}`))
	f.Add([]byte(strings.Repeat(`{"a":`, 128) + `0` + strings.Repeat(`}`, 128)))
	f.Add([]byte(`{"receiptVersion":"not-an-int","months":-1,"quotes":{"VTI":{"priceUsd":"bad"}}}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var receipt ForecastReceipt
		_ = json.Unmarshal(raw, &receipt)
		_, _ = canonicalReceiptJSON(raw)
		if len(receipt.EffectivePlan) > 0 {
			_, _ = canonicalReceiptJSON(receipt.EffectivePlan)
		}
		if len(receipt.History) > 0 {
			_, _ = canonicalReceiptJSON(receipt.History)
		}
	})
}

func FuzzECBRateSelectionRead(f *testing.F) {
	f.Add(`<?xml version="1.0" encoding="UTF-8"?>
<gesmes:Envelope xmlns:gesmes="http://www.gesmes.org/xml/2002-08-01" xmlns="http://www.ecb.int/vocabulary/2002-08-01/eurofxref">
  <gesmes:subject>Reference rates</gesmes:subject>
  <gesmes:Sender><gesmes:name>European Central Bank</gesmes:name></gesmes:Sender>
  <Cube>
    <Cube time="2026-01-09"><Cube currency="USD" rate="1.20"/><Cube currency="GBP" rate="0.75"/></Cube>
    <Cube time="2026-01-08"><Cube currency="USD" rate="1.20"/><Cube currency="GBP" rate="0.80"/></Cube>
  </Cube>
</gesmes:Envelope>`)
	f.Add(`<?xml version="1.0" encoding="UTF-8"?><gesmes:Envelope xmlns:gesmes="http://www.gesmes.org/xml/2002-08-01" xmlns="http://www.ecb.int/vocabulary/2002-08-01/eurofxref"><Cube><Cube time="bad-date"><Cube currency="USD" rate="NaN"/><Cube currency="GBP" rate="-1.5"/></Cube></Cube></gesmes:Envelope>`)
	f.Add(`<?xml version="1.0" encoding="UTF-8"?><gesmes:Envelope xmlns:gesmes="http://www.gesmes.org/xml/2002-08-01" xmlns="http://www.ecb.int/vocabulary/2002-08-01/eurofxref"><Cube><Cube time="2026-01-09"><Cube currency="USD" rate="0"/><Cube currency="GBP" rate="1e309"/></Cube></Cube></gesmes:Envelope>trailing`)
	f.Add(`<!DOCTYPE Envelope [<!ENTITY x "y">]><gesmes:Envelope/>`)
	f.Add(`<gesmes:Envelope><Cube><Cube time="2026-01-09">`)
	f.Add(``)
	f.Fuzz(func(t *testing.T, raw string) {
		sel := ECBRateSelection{Currencies: []string{"USD", "GBP"}}
		_, _ = sel.Read(strings.NewReader(raw))
	})
}

func FuzzCurrencyAmountMinorUnits(f *testing.F) {
	for _, seed := range []struct {
		currency string
		amount   string
	}{
		{"USD", "0"},
		{"USD", "0.00"},
		{"USD", "-0.00"},
		{"USD", "1234.56"},
		{"USD", "-1234.56"},
		{"USD", "92233720368547758.07"},
		{"USD", "-92233720368547758.08"},
		{"USD", "92233720368547758.08"},
		{"USD", "10.005"},
		{"JPY", "1000"},
		{"JPY", "-1"},
		{"JPY", "10.5"},
		{"BHD", "12.345"},
		{"BHD", "-0.001"},
		{"BHD", "12.3456"},
		{"EUR", "42.10"},
		{"EUR", "NaN"},
		{"EUR", "Inf"},
		{"EUR", ""},
		{"INVALID", "10.00"},
		{"", "10.00"},
		{"XXX", "10.00"},
	} {
		f.Add(seed.currency, seed.amount)
	}
	f.Fuzz(func(t *testing.T, currency, amount string) {
		minor, err := (CurrencyAmount{Currency: currency, Amount: amount}).MinorUnits()
		if err != nil {
			return
		}
		roundTrip := currencyAmount(currency, minor)
		rtMinor, err := roundTrip.MinorUnits()
		if err != nil {
			t.Fatalf("CurrencyAmount{%q, %q}.MinorUnits() = %d -> %+v failed round-trip: %v", currency, amount, minor, roundTrip, err)
		}
		if rtMinor != minor {
			t.Fatalf("CurrencyAmount{%q, %q}.MinorUnits() round-trip mismatch: %d != %d (via %+v)", currency, amount, rtMinor, minor, roundTrip)
		}
	})
}

func FuzzCompareOpsRequestUnmarshalJSON(f *testing.F) {
	for _, seed := range [][]byte{
		[]byte(`{"scenario":"base","sourceId":"ira-1","destinationId":"roth-1","month":1,"amounts":[{"currency":"USD","amount":"10000.00"}]}`),
		[]byte(`{"ownerBirthDate":"1953-06-15","firstCalendarYear":2026,"years":5,"accounts":[{"id":"ira-1","type":"traditional_ira","priorDecemberBalance":{"currency":"USD","amount":"500000.00"}}]}`),
		[]byte(`{"spouses":[{"birthDate":"1964-01-15","monthlyPia":{"currency":"USD","amount":"2500.00"},"deathMonth":"2054-01"}]}`),
		[]byte(`{"openingBalance":{"currency":"USD","amount":"50000.00"},"openingBasis":{"currency":"USD","amount":"30000.00"},"years":[{"year":2026,"qualifiedExpenses":{"currency":"USD","amount":"10000.00"}}]}`),
		[]byte(`{"startYear":2026,"ownerAge":45,"horizonYears":20,"coverage":"self","openingHsaBalance":{"currency":"USD","amount":"15000.00"},"annualQualifiedMedicalExpenses":{"currency":"USD","amount":"2000.00"},"alternativeAnnualReturn":0.06,"alternativeAnnualYieldRate":0.02,"alternativeYieldTaxKind":"qualified","longTermCapitalGainsRate":0.15,"terminalWithdrawalKind":"qualified"}`),
		[]byte(`{"coverageStartMonth":"2026-01","medicareStartMonth":"2028-01","state":"CA","householdSize":2,"filingStatus":"married_joint","ordinaryIncome":{"currency":"USD","amount":"80000.00"},"marketplace":{"monthlyEnrollmentPremium":{"currency":"USD","amount":"1200.00"},"monthlyBenchmarkPremium":{"currency":"USD","amount":"1300.00"},"eligibility":"eligible"}}`),
		[]byte(`{}`),
		[]byte(``),
		[]byte(`null`),
		[]byte(`[]`),
		[]byte(`{"unknownField":123,"scenario":""}`),
		[]byte(`{"scenario":"base","scenario":"dup"}`),
		[]byte(`{"annualRealDiscountRate":1e309,"alternativeAnnualReturn":-0.5}`),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var roth RothConversionComparisonRequest
		_ = json.Unmarshal(raw, &roth)

		var rmd RMDScheduleRequest
		_ = json.Unmarshal(raw, &rmd)

		var ss SocialSecurityClaimingRequest
		_ = json.Unmarshal(raw, &ss)

		var edu Education529ComparisonRequest
		_ = json.Unmarshal(raw, &edu)

		var hsa HSAStrategyComparisonRequest
		_ = json.Unmarshal(raw, &hsa)

		var hb HealthcareBridgeRequest
		_ = json.Unmarshal(raw, &hb)
	})
}
