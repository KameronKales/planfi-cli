# Close a household month, bridge net worth to the cent, and review compliance deadlines

This walkthrough creates a temporary synthetic SQLite household offline and exercises the complete C7 close workflow: checking 6-gate monthly close readiness across `open`, `needs_reconciliation`, `ready`, and `closed` states (`ops monthly-close-status`), persisting immutable revision-1 `VersionedEnvelope[MonthlyClose]` snapshots with C0 provenance and 18-domain `audit-log` visibility (`ops close-month`, `ops household-state`, `ops audit-log`), decomposing exact-cent net worth change across both date mode and saved-close mode (`ops net-worth-bridge`), aggregating statutory and household compliance deadlines without fabricating local schedules or leaking document URIs (`ops household-deadlines`), and enforcing read-only vs. `--allow-writes` controls in `planfi mcp`.

```sh
set -eu
db="$(mktemp -d)/monthly-close.sqlite"

# 1. Seed C0 provenance (entity + documents), Budget cash, paired card payment,
#    mortgage P/I/escrow, brokerage flow + trade commission, home, vehicle, IRA, and LLC.
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"rental-llc","kind":"llc","displayName":"Oak Street Holdings LLC"}}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{
  "effectiveAt": "2026-06-30",
  "payload": {
    "id": "doc-june-close-2026",
    "kind": "statement",
    "title": "June 2026 Monthly Close Packet",
    "uri": "file:///demo/2026-06-close.pdf",
    "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "effectiveDate": "2026-06-30",
    "verifiedAt": "2026-06-30T20:00:00Z",
    "linkedRefs": ["entity:alex"]
  }
}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{
  "effectiveAt": "2025-01-01",
  "payload": {
    "id": "doc-trust-summary",
    "kind": "trust",
    "title": "Family Trust Summary",
    "uri": "file:///demo/private/family-trust.pdf",
    "sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    "effectiveDate": "2025-01-01",
    "expiresOn": "2026-09-01",
    "linkedRefs": ["entity:alex"]
  }
}
JSON
./planfi --db "$db" --json ops set-opening-cash <<'JSON'
{"date":"2026-05-01","amount":{"currency":"USD","amount":"10000.00"}}
JSON
./planfi --db "$db" --json ops reconcile-month <<'JSON'
{"month":"2026-05","actual":{"currency":"USD","amount":"10000.00"}}
JSON

# Credit card register: -$500.00 on 2026-05-31; +$500.00 paired payment and -$700.00 spend in June.
./planfi --db "$db" --json ops import-bank-statement <<'JSON'
{
  "bankId": "cc-bank",
  "accountId": "cc-acct",
  "destination": "card-1",
  "statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n<OFX>\n<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20260531120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n<CREDITCARDMSGSRSV1><CCSTMTTRNRS><TRNUID>cc-may<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n<CCSTMTRS><CURDEF>USD<CCACCTFROM><ACCTID>cc-acct</CCACCTFROM>\n<BANKTRANLIST><DTSTART>20260501000000<DTEND>20260531120000\n<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260520120000<TRNAMT>-500.00<FITID>card-may-1<NAME>May Groceries</STMTTRN>\n</BANKTRANLIST><LEDGERBAL><BALAMT>-500.00<DTASOF>20260531120000</LEDGERBAL></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>\n"
}
JSON
./planfi --db "$db" --json ops import-bank-statement <<'JSON'
{
  "bankId": "cc-bank",
  "accountId": "cc-acct",
  "destination": "card-1",
  "statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n<OFX>\n<SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20260630120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1>\n<CREDITCARDMSGSRSV1><CCSTMTTRNRS><TRNUID>cc-jun<STATUS><CODE>0<SEVERITY>INFO</STATUS>\n<CCSTMTRS><CURDEF>USD<CCACCTFROM><ACCTID>cc-acct</CCACCTFROM>\n<BANKTRANLIST><DTSTART>20260601000000<DTEND>20260630120000\n<STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20260605120000<TRNAMT>500.00<FITID>card-jun-pay<NAME>Card Payment</STMTTRN>\n<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260612120000<TRNAMT>-700.00<FITID>card-jun-groc<NAME>Market</STMTTRN>\n</BANKTRANLIST><LEDGERBAL><BALAMT>-700.00<DTASOF>20260630120000</LEDGERBAL></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>\n",
  "transfers": {
    "card-jun-pay": {"id": "card-pay-jun", "counterparty": "checking-1", "cardPayment": true}
  }
}
JSON
./planfi --db "$db" --json ops import-bank-statement <<'JSON'
{
  "bankId": "chk-bank",
  "accountId": "chk-acct",
  "destination": "checking-1",
  "statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\nSECURITY:NONE\nENCODING:USASCII\nCHARSET:1252\nCOMPRESSION:NONE\nOLDFILEUID:NONE\nNEWFILEUID:NONE\n\n<OFX><SIGNONMSGSRSV1><SONRS><STATUS><CODE>0<SEVERITY>INFO</STATUS><DTSERVER>20260630120000<LANGUAGE>ENG</SONRS></SIGNONMSGSRSV1><BANKMSGSRSV1><STMTTRNRS><TRNUID>chk-jun<STATUS><CODE>0<SEVERITY>INFO</STATUS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>chk-bank<ACCTID>chk-acct<ACCTTYPE>CHECKING</BANKACCTFROM><BANKTRANLIST><DTSTART>20260601000000<DTEND>20260630120000\n<STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260605120000<TRNAMT>-500.00<FITID>chk-card-pay<NAME>Card Payment</STMTTRN>\n</BANKTRANLIST><LEDGERBAL><BALAMT>9700.00<DTASOF>20260630120000</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\n",
  "transfers": {
    "chk-card-pay": {"id": "card-pay-jun", "counterparty": "card-1", "cardPayment": true}
  }
}
JSON

# June checking activity: +$6,000 paycheck, -$1,500 groceries, -$1,500 brokerage transfer, -$1,000 taxes.
./planfi --db "$db" --json ops save-manual-posting <<'JSON'
{"id":"jun-paycheck","destination":"checking-1","date":"2026-06-01","payee":"Employer Payroll","amount":{"currency":"USD","amount":"6000.00"},"category":"income"}
JSON
./planfi --db "$db" --json ops save-manual-posting <<'JSON'
{"id":"jun-groceries","destination":"checking-1","date":"2026-06-04","payee":"Corner Market","amount":{"currency":"USD","amount":"-1500.00"},"category":"groceries"}
JSON
./planfi --db "$db" --json ops save-manual-posting <<'JSON'
{"id":"jun-brok-xfer","destination":"checking-1","date":"2026-06-10","payee":"Brokerage Transfer","amount":{"currency":"USD","amount":"-1500.00"},"category":"investing"}
JSON
./planfi --db "$db" --json ops save-manual-posting <<'JSON'
{"id":"jun-tax","destination":"checking-1","date":"2026-06-15","payee":"US Treasury","amount":{"currency":"USD","amount":"-1000.00"},"category":"taxes"}
JSON

# Mortgage ($200,000 principal, $2,000 opening escrow), -$1,800 split payment, and -$400 escrow tax disbursement.
./planfi --db "$db" --json ops save-lender-loan <<'JSON'
{"id":"mortgage-1","date":"2026-05-01","principal":{"currency":"USD","amount":"200000.00"},"openingEscrow":{"currency":"USD","amount":"2000.00"}}
JSON
mtg_json="$(./planfi --db "$db" --json ops save-manual-posting <<'JSON'
{"id":"jun-mortgage","destination":"checking-1","date":"2026-06-06","payee":"Lender Servicer","amount":{"currency":"USD","amount":"-1800.00"},"category":"housing"}
JSON
)"
mtg_rev="$(printf '%s' "$mtg_json" | sed -n 's/.*"revision":"\([^"]*\)".*/\1/p')"
./planfi --db "$db" --json ops record-loan-payment <<JSON
{"destination":"checking-1","fitId":"jun-mortgage","revision":"$mtg_rev","loanId":"mortgage-1","principal":{"currency":"USD","amount":"600.00"},"interest":{"currency":"USD","amount":"900.00"},"escrow":{"currency":"USD","amount":"300.00"}}
JSON
./planfi --db "$db" --json ops record-escrow-disbursement <<'JSON'
{"loanId":"mortgage-1","id":"escrow-tax-jun","date":"2026-06-20","category":"property-tax","amount":{"currency":"USD","amount":"400.00"}}
JSON

# Taxable brokerage ($50,000 -> +$1,500 flow -> $9.95 trade commission -> $52,700 closing), home, and vehicle.
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brok-1",
    "name": "Taxable Brokerage",
    "owners": ["alex"],
    "institution": "Example Brokerage",
    "kind": "brokerage",
    "asOf": "2026-05-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "50000.00"}},
    "holdings": [
      {"name": "Settlement Cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "5000.00"}},
      {"symbol": "VTI", "name": "Total Stock Market ETF", "assetClass": "us_equity", "value": {"currency": "USD", "amount": "45000.00"}, "costBasis": {"currency": "USD", "amount": "45000.00"}, "lot": {"id": "lot-init", "acquired": "2025-01-15", "shares": 450}}
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-investment-flow <<'JSON'
{"id":"flow-jun-1","date":"2026-06-10","toAccount":"brok-1","amount":{"currency":"USD","amount":"1500.00"}}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "revision": "1",
  "account": {
    "id": "brok-1",
    "name": "Taxable Brokerage",
    "owners": ["alex"],
    "institution": "Example Brokerage",
    "kind": "brokerage",
    "asOf": "2026-06-10",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "51500.00"}},
    "holdings": [
      {"name": "Settlement Cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "6500.00"}},
      {"symbol": "VTI", "name": "Total Stock Market ETF", "assetClass": "us_equity", "value": {"currency": "USD", "amount": "45000.00"}, "costBasis": {"currency": "USD", "amount": "45000.00"}, "lot": {"id": "lot-init", "acquired": "2025-01-15", "shares": 450}}
    ]
  }
}
JSON
./planfi --db "$db" --json ops post-brokerage-trade <<'JSON'
{
  "account": "brok-1",
  "revision": "2",
  "trade": {
    "id": "trade-jun-1",
    "date": "2026-06-10",
    "side": "buy",
    "symbol": "VTI",
    "shares": 10,
    "price": {"currency": "USD", "amount": "100.00"},
    "commission": {"currency": "USD", "amount": "9.95"}
  }
}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "revision": "3",
  "account": {
    "id": "brok-1",
    "name": "Taxable Brokerage",
    "owners": ["alex"],
    "institution": "Example Brokerage",
    "kind": "brokerage",
    "asOf": "2026-06-30",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "52700.00"}}
  }
}
JSON
./planfi --db "$db" --json ops save-real-estate-property <<'JSON'
{
  "property": {
    "id": "home-1",
    "name": "Primary Residence",
    "kind": "primary_residence",
    "owner": "alex",
    "purchaseDate": "2024-01-15",
    "purchasePrice": {"currency": "USD", "amount": "350000.00"},
    "primaryResidenceStartDate": "2024-01-15",
    "primaryResidenceEndDate": "2026-12-31",
    "lenderLoanId": "mortgage-1"
  }
}
JSON
./planfi --db "$db" --json ops save-other-asset <<'JSON'
{"effectiveAt":"2026-05-31","payload":{"id":"car-1","name":"Family Vehicle","kind":"vehicle","valuationUsd":{"currency":"USD","amount":"20000.00"},"valuedAsOf":"2026-05-31"}}
JSON
./planfi --db "$db" --json ops save-other-asset <<'JSON'
{"effectiveAt":"2026-06-30","expectedRevision":"1","payload":{"id":"car-1","name":"Family Vehicle","kind":"vehicle","valuationUsd":{"currency":"USD","amount":"19650.00"},"valuedAsOf":"2026-06-30"}}
JSON
```

Now step through the `MonthlyClose` readiness state machine (`open` -> `needs_reconciliation` -> `ready` -> `closed`), persist immutable revision-1 closes for `2026-05` and `2026-06`, verify duplicate close rejection (`already_exists`), and inspect `household-state` and 18-domain `audit-log`:

```sh
# 2. MonthlyClose readiness checks: open (2026-06-29), stale 8d quote (needs_reconciliation), then ready.
./planfi --db "$db" --json ops monthly-close-status <<'JSON'
{"month":"2026-06","asOf":"2026-06-29","quoteMaxAgeDays":7}
JSON

# Reconcile card-1 (May & June), checking-1 (June), and Budget 2026-06 ($9,700.00).
./planfi --db "$db" --json ops finish-bank-reconciliation <<'JSON'
{"destination":"card-1","date":"2026-05-31","opening":{"date":"2026-05-01","amount":{"currency":"USD","amount":"0.00"}},"bankClose":{"currency":"USD","amount":"-500.00"}}
JSON
./planfi --db "$db" --json ops finish-bank-reconciliation <<'JSON'
{"destination":"card-1","date":"2026-06-30","bankClose":{"currency":"USD","amount":"-700.00"}}
JSON
./planfi --db "$db" --json ops finish-bank-reconciliation <<'JSON'
{"destination":"checking-1","date":"2026-06-30","opening":{"date":"2026-06-01","amount":{"currency":"USD","amount":"10000.00"}},"bankClose":{"currency":"USD","amount":"9700.00"}}
JSON
./planfi --db "$db" --json ops reconcile-month <<'JSON'
{"month":"2026-06","actual":{"currency":"USD","amount":"9700.00"}}
JSON

# Close 2026-05 first with its 2026-05-31 VTI quote and $400,000.00 home market value.
./planfi --db "$db" --json ops save-quotes <<'JSON'
{"items":[{"symbol":"VTI","price":{"currency":"USD","amount":"100.00"},"asOf":"2026-05-31T20:00:00Z","source":"synthetic-feed"}]}
JSON
./planfi --db "$db" --json ops close-month <<'JSON'
{"month":"2026-05","asOf":"2026-06-01","quoteMaxAgeDays":7,"realEstateMarketValues":{"home-1":{"currency":"USD","amount":"400000.00"}},"actorEntityId":"alex","notes":"May 2026 close"}
JSON

# Save a 2026-06-22 VTI quote (8 days before 2026-06-30 -> needs_reconciliation), then refresh to 2026-06-30 (ready).
./planfi --db "$db" --json ops save-quotes <<'JSON'
{"items":[{"symbol":"VTI","price":{"currency":"USD","amount":"101.00"},"asOf":"2026-06-22T20:00:00Z","source":"synthetic-feed"}]}
JSON
./planfi --db "$db" --json ops monthly-close-status <<'JSON'
{"month":"2026-06","asOf":"2026-07-02","quoteMaxAgeDays":7,"realEstateMarketValues":{"home-1":{"currency":"USD","amount":"403000.00"}}}
JSON
./planfi --db "$db" --json ops save-quotes <<'JSON'
{"items":[{"symbol":"VTI","price":{"currency":"USD","amount":"102.60"},"asOf":"2026-06-30T20:00:00Z","source":"synthetic-feed"}]}
JSON
./planfi --db "$db" --json ops monthly-close-status <<'JSON'
{"month":"2026-06","asOf":"2026-07-02","quoteMaxAgeDays":7,"realEstateMarketValues":{"home-1":{"currency":"USD","amount":"403000.00"}}}
JSON

# Persist immutable revision-1 close for 2026-06 with C0 provenance.
./planfi --db "$db" --json ops close-month <<'JSON'
{"month":"2026-06","asOf":"2026-07-02","quoteMaxAgeDays":7,"realEstateMarketValues":{"home-1":{"currency":"USD","amount":"403000.00"}},"actorEntityId":"alex","sourceDocId":"doc-june-close-2026","notes":"June 2026 books locked cleanly."}
JSON

# Duplicate close-month fails closed with already_exists (zero mutation).
./planfi --db "$db" --json ops close-month <<'JSON' || true
{"month":"2026-06","asOf":"2026-07-03","quoteMaxAgeDays":7}
JSON

# Inspect household-state (monthlyCloses digest) and 18-domain audit-log (monthly-close).
./planfi --db "$db" --json ops household-state <<'JSON'
{}
JSON
./planfi --db "$db" --json ops audit-log <<'JSON'
{"targetRef":{"domain":"monthly-close","keyParts":["2026-06"]}}
JSON
```

Next, run `ops net-worth-bridge` in date mode (`$281,500.00 -> $286,850.00` with exact `$0.00` residual), verify incomplete real-estate handling (omitting `home-1` market value never substitutes the `$350,000.00` purchase price), and run saved-close mode (`fromCloseMonth: "2026-05"`, `toCloseMonth: "2026-06"`):

```sh
# 3. Exact-cent NetWorthBridge: date mode, incomplete endpoint check, and saved-close mode.
./planfi --db "$db" --json ops net-worth-bridge <<'JSON'
{
  "fromDate": "2026-05-31",
  "toDate": "2026-06-30",
  "fromRealEstateMarketValues": {"home-1": {"currency": "USD", "amount": "400000.00"}},
  "toRealEstateMarketValues": {"home-1": {"currency": "USD", "amount": "403000.00"}}
}
JSON

./planfi --db "$db" --json ops net-worth-bridge <<'JSON'
{
  "fromDate": "2026-05-31",
  "toDate": "2026-06-30",
  "fromRealEstateMarketValues": {"home-1": {"currency": "USD", "amount": "400000.00"}}
}
JSON

./planfi --db "$db" --json ops net-worth-bridge <<'JSON'
{"fromCloseMonth":"2026-05","toCloseMonth":"2026-06"}
JSON
```

Finally, add a Traditional IRA for SECURE 2.0 RMD calculation, query `ops household-deadlines` across `2026-06-01`..`2029-02-01` (verifying IRC § 7503 holiday shifts `2028-04-18` and `2029-01-16`, `$10,000.00` first-year RBD on `2027-04-01`, missing-schedule non-fabrication for `rental-llc`, and zero URI leakage), observe post-close drift on `monthly-close-status`, and confirm default read-only `planfi mcp` permits close reads while rejecting `close-month`:

```sh
# 4. HouseholdDeadlines: IRC 6654/7503 shifts, SECURE 2.0 RMD ($10,000.00), URI privacy, and missingInputs.
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "account": {
    "id": "ira-alex",
    "name": "Alex Traditional IRA",
    "owners": ["alex"],
    "institution": "Example Custody",
    "kind": "traditional-ira",
    "asOf": "2025-12-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "265000.00"}}
  }
}
JSON
./planfi --db "$db" --json ops household-deadlines <<'JSON'
{
  "from": "2026-06-01",
  "through": "2029-02-01",
  "asOf": "2026-06-15",
  "owners": [{"id": "alex", "birthDate": "1953-06-10"}],
  "includeStatutoryDefaults": true
}
JSON

# Post-close bank edit surfaces changedSinceClose=true while closedRecord stays immutable.
./planfi --db "$db" --json ops save-manual-posting <<'JSON'
{"id":"jul-coffee","destination":"checking-1","date":"2026-07-05","payee":"Cafe","amount":{"currency":"USD","amount":"-12.50"},"category":"dining"}
JSON
./planfi --db "$db" --json ops monthly-close-status <<'JSON'
{"month":"2026-06","asOf":"2026-07-16"}
JSON

# 5. Default read-only MCP allows monthly-close-status, net-worth-bridge, and household-deadlines,
#    and blocks close-month with write_not_permitted.
./planfi --db "$db" mcp <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"monthly-close-status","request":{"month":"2026-06","asOf":"2026-07-16"}}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"net-worth-bridge","request":{"fromCloseMonth":"2026-05","toCloseMonth":"2026-06"}}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"close-month","request":{"month":"2026-07","asOf":"2026-08-02"}}}}
JSONL
```

The clean saved-close `ops net-worth-bridge` result reconciles to the exact integer cent (`$281,500.00 + $2,300.00 + $1,209.95 + $600.00 + $2,650.00 - $1,409.95 + $0.00 == $286,850.00`) with zero card-payment or checking-to-brokerage double-counting:

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "fromDate": "2026-05-31",
    "toDate": "2026-06-30",
    "fromCloseMonth": "2026-05",
    "toCloseMonth": "2026-06",
    "currency": "USD",
    "complete": true,
    "reconciledToCent": true,
    "openingNetWorth": {"status": "known", "value": {"currency": "USD", "amount": "281500.00"}},
    "closingNetWorth": {"status": "known", "value": {"currency": "USD", "amount": "286850.00"}},
    "netWorthChange": {"status": "known", "value": {"currency": "USD", "amount": "5350.00"}},
    "netCashSavings": {"currency": "USD", "amount": "2300.00"},
    "marketReturn": {"currency": "USD", "amount": "1209.95"},
    "debtPrincipalPaydown": {"currency": "USD", "amount": "600.00"},
    "assetValuationDelta": {"currency": "USD", "amount": "2650.00"},
    "taxesAndFees": {"currency": "USD", "amount": "1409.95"},
    "unexplainedResidual": {"currency": "USD", "amount": "0.00"},
    "residualBreakdown": [],
    "missingInputs": []
  }
}
```

**Offline and non-execution limits:** PlanFi evaluates monthly close readiness, persists immutable v1 `MonthlyClose` snapshots (`schema v20`), reconciles exact-cent net worth bridges, and aggregates compliance deadlines 100% offline. Reopening or mutating an already-closed v1 `MonthlyClose` record is unsupported (post-close edits surface via `changedSinceClose` / `changedDomainsSinceClose` instead). PlanFi never runs background cron or push-notification daemons, never substitutes real estate purchase price for market value, never fabricates state LLC or county property-tax due dates, and never exposes local `file:///` document URIs or advisor contact details in `household-deadlines`.
