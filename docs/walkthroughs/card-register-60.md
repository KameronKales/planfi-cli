# Card register 60

2024-01-31  Checking $940.00  Card owed $40.00  Groceries $100.00  Net assets $900.00
Groceries remaining $100.00  Card payment reserve $40.00  Unassigned $800.00  Available to assign $800.00

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2024-01-01", "amount": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "january-groceries",
  "date": "2024-01-01",
  "to": "groceries",
  "amount": {"currency": "USD", "amount": "200.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "demo",
  "accountId": "CARD-X",
  "destination": "visa",
  "statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n<OFX>\n<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20240131120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n<CREDITCARDMSGSRSV1><CCSTMTTRNRS><TRNUID>demo<STATUS><CODE>0<SEVERITY>INFO</STATUS><CCSTMTRS><CURDEF>USD<CCACCTFROM><ACCTID>CARD-X</CCACCTFROM><BANKTRANLIST><DTSTART>20240101000000<DTEND>20240131120000\n<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20240110120000<TRNAMT>-120.00<FITID>P1<NAME>Groceries</STMTTRN>\n<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20240111120000<TRNAMT>20.00<FITID>R1<NAME>Groceries refund</STMTTRN>\n<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20240120120000<TRNAMT>60.00<FITID>PAY1<NAME>Checking payment</STMTTRN>\n</BANKTRANLIST><LEDGERBAL><BALAMT>-40.00<DTASOF>20240131120000</LEDGERBAL></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>\n",
  "allocations": {
    "P1": [{"category": "groceries", "amount": {"currency": "USD", "amount": "120.00"}}],
    "R1": [{"category": "groceries", "amount": {"currency": "USD", "amount": "20.00"}}]
  },
  "transfers": {"PAY1": {"id": "payment-jan", "counterparty": "checking", "cardPayment": true}}
}
JSON

./planfi --db "$work/household.sqlite" ops bank-transfers <<'JSON'
{}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "demo",
  "accountId": "CARD-X",
  "destination": "visa",
  "statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n<OFX>\n<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20240131120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n<CREDITCARDMSGSRSV1><CCSTMTTRNRS><TRNUID>demo<STATUS><CODE>0<SEVERITY>INFO</STATUS><CCSTMTRS><CURDEF>USD<CCACCTFROM><ACCTID>CARD-X</CCACCTFROM><BANKTRANLIST><DTSTART>20240101000000<DTEND>20240131120000\n<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20240110120000<TRNAMT>-120.00<FITID>P1<NAME>Groceries</STMTTRN>\n<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20240111120000<TRNAMT>20.00<FITID>R1<NAME>Groceries refund</STMTTRN>\n<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20240120120000<TRNAMT>60.00<FITID>PAY1<NAME>Checking payment</STMTTRN>\n</BANKTRANLIST><LEDGERBAL><BALAMT>-40.00<DTASOF>20240131120000</LEDGERBAL></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>\n",
  "allocations": {
    "P1": [{"category": "groceries", "amount": {"currency": "USD", "amount": "120.00"}}],
    "R1": [{"category": "groceries", "amount": {"currency": "USD", "amount": "20.00"}}]
  },
  "transfers": {"PAY1": {"id": "payment-jan", "counterparty": "checking", "cardPayment": true}}
}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "111111111",
  "accountId": "FICT-1001",
  "destination": "checking",
  "statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n<OFX>\n<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20240131120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n<BANKMSGSRSV1><STMTTRNRS><TRNUID>fixture-january<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n<STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>111111111<ACCTID>FICT-1001<ACCTTYPE>CHECKING</BANKACCTFROM>\n<BANKTRANLIST><DTSTART>20240101000000<DTEND>20240131120000\n<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20240120120000<TRNAMT>-60.00<FITID>CP1<NAME>Visa payment</STMTTRN>\n</BANKTRANLIST><LEDGERBAL><BALAMT>940.00<DTASOF>20240131120000</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n",
  "transfers": {"CP1": {"id": "payment-jan", "counterparty": "visa", "cardPayment": true}}
}
JSON

./planfi --db "$work/household.sqlite" ops bank-transfers <<'JSON'
{}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "111111111",
  "accountId": "FICT-1001",
  "destination": "checking",
  "statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n<OFX>\n<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20240131120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n<BANKMSGSRSV1><STMTTRNRS><TRNUID>fixture-january<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n<STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>111111111<ACCTID>FICT-1001<ACCTTYPE>CHECKING</BANKACCTFROM>\n<BANKTRANLIST><DTSTART>20240101000000<DTEND>20240131120000\n<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20240120120000<TRNAMT>-60.00<FITID>CP1<NAME>Visa payment</STMTTRN>\n</BANKTRANLIST><LEDGERBAL><BALAMT>940.00<DTASOF>20240131120000</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n",
  "transfers": {"CP1": {"id": "payment-jan", "counterparty": "visa", "cardPayment": true}}
}
JSON

./planfi --db "$work/household.sqlite" ops finish-bank-reconciliation <<'JSON'
{
  "destination": "checking",
  "date": "2024-01-31",
  "opening": {"date": "2024-01-01", "amount": {"currency": "USD", "amount": "1000.00"}}
}
JSON

./planfi --db "$work/household.sqlite" ops finish-bank-reconciliation <<'JSON'
{
  "destination": "visa",
  "date": "2024-01-31",
  "opening": {"date": "2024-01-01", "amount": {"currency": "USD", "amount": "0.00"}}
}
JSON

./planfi --db "$work/household.sqlite" ops category-spending <<'JSON'
{"month": "2024-01"}
JSON

./planfi --db "$work/household.sqlite" ops example

./planfi --db "$work/household.sqlite" ops create-scenario <<'JSON'
{
  "scenario": "card-example",
  "plan": {
    "age": 40,
    "retirementAge": 65,
    "years": 30,
    "lifeExpectancy": 90,
    "desiredAnnualSpend": {"currency": "USD", "amount": "36000.00"},
    "safeWithdrawalRate": 0.04,
    "inflationRate": 0.02,
    "stocks": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "cash": {
      "initialValue": {"currency": "USD", "amount": "0.00"},
      "monthlyContribution": {"currency": "USD", "amount": "0.00"},
      "annualAppreciationRate": 0
    },
    "debts": [
      {
        "name": "visa",
        "balance": {"currency": "USD", "amount": "0.00"},
        "rate": 0,
        "minPayment": {"currency": "USD", "amount": "0.00"}
      }
    ]
  }
}
JSON

./planfi --db "$work/household.sqlite" ops use-budget-cash <<'JSON'
{"scenario": "card-example", "action": "link", "month": "2024-01", "revision": 1}
JSON

./planfi --db "$work/household.sqlite" ops forecast-with-accounts <<'JSON'
{
  "scenario": "card-example",
  "accountIds": [],
  "months": 1,
  "cardLiabilities": [{"destination": "visa", "date": "2024-01-31"}]
}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2024-01-31"}
JSON
```
