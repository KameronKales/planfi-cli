# Category envelopes

2024-01-31  $850.00 cash = $500.00 unassigned + $300.00 repairs + $50.00 groceries
2024-02-01  $850.00 cash = $500.00 unassigned + $275.00 repairs + $75.00 groceries

Run these commands in order in a POSIX shell beside a PlanFi executable that lists the operations below. The sample uses a temporary directory.

```sh
work=$(mktemp -d)

./planfi --db "$work/household.sqlite" ops set-opening-cash <<'JSON'
{"date": "2024-01-01", "amount": {"currency": "USD", "amount": "1000.00"}}
JSON

./planfi --db "$work/household.sqlite" ops import-bank-statement <<'JSON'
{
  "bankId": "111111111",
  "accountId": "FICT-1001",
  "destination": "checking",
  "statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n<OFX>\n<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20240131120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n<BANKMSGSRSV1><STMTTRNRS><TRNUID>fixture-january<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n<STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>111111111<ACCTID>FICT-1001<ACCTTYPE>CHECKING</BANKACCTFROM>\n<BANKTRANLIST><DTSTART>20240101000000<DTEND>20240131120000\n<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20240115120000<TRNAMT>-150.00<FITID>GROC-1<NAME>Grocer</STMTTRN>\n</BANKTRANLIST><LEDGERBAL><BALAMT>850.00<DTASOF>20240131120000</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n",
  "allocations": {"GROC-1": [{"category": "groceries", "amount": {"currency": "USD", "amount": "150.00"}}]}
}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "repair-fund",
  "date": "2024-01-01",
  "to": "car",
  "amount": {"currency": "USD", "amount": "300.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "grocery-fund",
  "date": "2024-01-01",
  "to": "groceries",
  "amount": {"currency": "USD", "amount": "200.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops move-category-funds <<'JSON'
{
  "id": "grocery-top-up",
  "date": "2024-02-01",
  "from": "car",
  "to": "groceries",
  "amount": {"currency": "USD", "amount": "25.00"}
}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2024-01-31"}
JSON

./planfi --db "$work/household.sqlite" ops category-envelopes <<'JSON'
{"date": "2024-02-01"}
JSON
```
