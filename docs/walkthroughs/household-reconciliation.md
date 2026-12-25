# Reconcile a whole household, verify 10-state completeness, and close with the 7th gate offline

This walkthrough creates a temporary synthetic SQLite household offline and exercises the complete A2 whole-household reconciliation loop: assessing 8-domain, 10-state completeness (`ops assess-financial-completeness`) consuming A1 `SyncCoverage` watermarks and pending `SourceRecord`s, previewing and committing atomic, idempotent cross-account and payroll reconciliation (`ops preview-household-reconciliation`, `ops reconcile-household`), verifying exact-cent conservation across Budget (`ops budget-month`), `NetWorthBridge` (`ops net-worth-bridge`), and `ExportBankJournal` (`ops export-bank-journal`) including corroborated fee-adjusted wires, exercising the auto-resolving C6 `ExceptionState` lifecycle (`open` -> `snoozed` -> `resolved` while leaving unrelated manual exceptions untouched), closing a month with the opt-in 7th `financial_completeness` gate (`ops monthly-close-status`, `ops close-month`), confirming closed-month immutability (`closedMonthsProtected`), and verifying default read-only `planfi mcp` write gating.

```sh
set -eu
db="$(mktemp -d)/household-reconciliation.sqlite"

# 1. Seed a synthetic 8-domain household for June 2026:
#    - entity:alex (payroll: $5,000.00 gross -> $3,215.48 net + $400.00 401k + $100.00 HSA)
#    - bank:checking ($10,000.00 opening -> $11,517.65 closing)
#    - bank:visa (-$450.00 opening + $450.00 payment -> $0.00 closing)
#    - account:vanguard-taxable ($20,000.00 + $1,000.00 flow -> $21,000.00 VTI + fresh quote)
#    - account:401k ($50,000.00 + $400.00 payroll flow -> $50,400.00)
#    - account:hsa ($4,000.00 + $100.00 payroll flow -> $4,100.00)
#    - loan:mortgage ($250,000.00 principal, $1,000.00 escrow)
#    - budget reconciled for 2026-05 ($10,000.00) and 2026-06 ($11,517.65)
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops set-opening-cash <<'JSON'
{"date":"2026-05-31","amount":{"currency":"USD","amount":"10000.00"}}
JSON
./planfi --db "$db" --json ops reconcile-month <<'JSON'
{"month":"2026-05","actual":{"currency":"USD","amount":"10000.00"}}
JSON
./planfi --db "$db" --json ops import-bank-statement <<'JSON'
{
  "bankId": "BANK-CHK",
  "accountId": "CHK-001",
  "destination": "checking",
  "statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>BANK-CHK<ACCTID>CHK-001<ACCTTYPE>CHECKING</BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20260605<TRNAMT>3215.48<FITID>CHK-PAY-1<NAME>ACME CORP DIRECT DEP</STMTTRN><STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260610<TRNAMT>-247.83<FITID>CHK-GROC-1<NAME>Whole Foods Market</STMTTRN><STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260615<TRNAMT>-1000.00<FITID>CHK-BROK-1<NAME>Vanguard Contribution</STMTTRN><STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260620<TRNAMT>-450.00<FITID>CHK-CARD-1<NAME>Visa Payment</STMTTRN></BANKTRANLIST><LEDGERBAL><BALAMT>11517.65<DTASOF>20260630</LEDGERBAL></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
}
JSON
./planfi --db "$db" --json ops finish-bank-reconciliation <<'JSON'
{"destination":"checking","date":"2026-06-30","opening":{"date":"2026-06-01","amount":{"currency":"USD","amount":"10000.00"}},"bankClose":{"currency":"USD","amount":"11517.65"}}
JSON

./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"account":{"id":"vanguard-taxable","name":"Vanguard Taxable","owners":["Alex"],"institution":"Vanguard","kind":"brokerage","asOf":"2026-05-31","balance":{"status":"known","value":{"currency":"USD","amount":"20000.00"}},"holdings":[{"name":"Vanguard Total Stock Market ETF","symbol":"VTI","value":{"currency":"USD","amount":"20000.00"},"assetClass":"us_equity"}]}}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"revision":"1","account":{"id":"vanguard-taxable","name":"Vanguard Taxable","owners":["Alex"],"institution":"Vanguard","kind":"brokerage","asOf":"2026-06-30","balance":{"status":"known","value":{"currency":"USD","amount":"21000.00"}},"holdings":[{"name":"Vanguard Total Stock Market ETF","symbol":"VTI","value":{"currency":"USD","amount":"21000.00"},"assetClass":"us_equity"}]}}
JSON
./planfi --db "$db" --json ops save-quotes <<'JSON'
{"items":[{"symbol":"VTI","price":{"currency":"USD","amount":"280.00"},"asOf":"2026-06-30T20:00:00Z","source":"synthetic-market"}]}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"account":{"id":"401k","name":"Employer 401k","owners":["Alex"],"institution":"Fidelity","kind":"401k","asOf":"2026-05-31","balance":{"status":"known","value":{"currency":"USD","amount":"50000.00"}}}}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"revision":"1","account":{"id":"401k","name":"Employer 401k","owners":["Alex"],"institution":"Fidelity","kind":"401k","asOf":"2026-06-30","balance":{"status":"known","value":{"currency":"USD","amount":"50400.00"}}}}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"account":{"id":"hsa","name":"Health Savings Account","owners":["Alex"],"institution":"Optum","kind":"hsa","asOf":"2026-05-31","balance":{"status":"known","value":{"currency":"USD","amount":"4000.00"}}}}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"revision":"1","account":{"id":"hsa","name":"Health Savings Account","owners":["Alex"],"institution":"Optum","kind":"hsa","asOf":"2026-06-30","balance":{"status":"known","value":{"currency":"USD","amount":"4100.00"}}}}
JSON
./planfi --db "$db" --json ops save-investment-flow <<'JSON'
{"id":"flow-brok-jun","date":"2026-06-16","toAccount":"vanguard-taxable","amount":{"currency":"USD","amount":"1000.00"}}
JSON
./planfi --db "$db" --json ops save-investment-flow <<'JSON'
{"id":"flow-401k-jun","date":"2026-06-08","toAccount":"401k","amount":{"currency":"USD","amount":"400.00"}}
JSON
./planfi --db "$db" --json ops save-investment-flow <<'JSON'
{"id":"flow-hsa-jun","date":"2026-06-08","toAccount":"hsa","amount":{"currency":"USD","amount":"100.00"}}
JSON
./planfi --db "$db" --json ops save-lender-loan <<'JSON'
{"id":"mortgage","date":"2026-05-01","principal":{"currency":"USD","amount":"250000.00"},"openingEscrow":{"currency":"USD","amount":"1000.00"}}
JSON
./planfi --db "$db" --json ops save-merchant-rule <<'JSON'
{"id":"rule-groceries","payeeContains":"Whole Foods","category":"groceries","destination":"checking"}
JSON

# Register A1 DataSources, ingest Visa/loan/payroll observations, and record SyncCoverage.
# Initially omit account:vanguard-taxable to demonstrate missing_coverage gating.
./planfi --db "$db" --json ops save-data-source <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "agg-banks",
    "name": "Synthetic Bank Aggregator",
    "kind": "aggregator",
    "providerLabel": "agg-banks",
    "supportedDomains": ["balances", "transactions"],
    "valuationPolicy": "observed",
    "defaultMaxStaleDays": 7,
    "bindings": [
      {"targetRef":"bank:checking","externalAccountId":"ext-chk","bankAccountKind":"deposit","supportedDomains":["balances","transactions"],"domainAuthority":{"balances":10,"transactions":10}},
      {"targetRef":"bank:visa","externalAccountId":"ext-visa","bankAccountKind":"credit-card","supportedDomains":["balances","transactions"],"domainAuthority":{"balances":10,"transactions":10}}
    ]
  }
}
JSON
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "agg-banks",
  "importedAt": "2026-06-30T23:05:00Z",
  "effectiveAt": "2026-06-30",
  "bankTransactions": [
    {"externalRecordId":"VISA-PMT-1","targetRef":"bank:visa","status":"posted","effectiveDate":"2026-06-21","observedAt":"2026-06-21T12:00:00Z","amount":{"currency":"USD","amount":"450.00"},"payee":"Payment Received"}
  ],
  "bankBalances": [
    {"externalRecordId":"chk-bal-may31","targetRef":"bank:checking","effectiveDate":"2026-05-31","balance":{"currency":"USD","amount":"10000.00"},"observedAt":"2026-05-31T23:00:00Z"},
    {"externalRecordId":"visa-bal-may31","targetRef":"bank:visa","effectiveDate":"2026-05-31","balance":{"currency":"USD","amount":"-450.00"},"observedAt":"2026-05-31T23:00:00Z"},
    {"externalRecordId":"visa-bal-jun30","targetRef":"bank:visa","effectiveDate":"2026-06-30","balance":{"currency":"USD","amount":"0.00"},"observedAt":"2026-06-30T23:00:00Z"}
  ]
}
JSON
./planfi --db "$db" --json ops finish-bank-reconciliation <<'JSON'
{"destination":"visa","date":"2026-06-30","opening":{"date":"2026-06-01","amount":{"currency":"USD","amount":"-450.00"}},"bankClose":{"currency":"USD","amount":"0.00"}}
JSON
for target in bank:checking bank:visa; do
  for dom in balances transactions; do
    ./planfi --db "$db" --json ops record-sync-coverage <<JSON
{"sourceId":"agg-banks","domain":"$dom","targetRef":"$target","status":"complete","coveredFrom":"2026-06-01","coveredThrough":"2026-06-30","lastSyncedAt":"2026-06-30T23:00:00Z","effectiveAt":"2026-06-30"}
JSON
  done
done

./planfi --db "$db" --json ops save-data-source <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "id": "agg-invest",
    "name": "Synthetic Investment Aggregator",
    "kind": "aggregator",
    "providerLabel": "agg-invest",
    "supportedDomains": ["balances", "holdings"],
    "valuationPolicy": "observed",
    "defaultMaxStaleDays": 7,
    "bindings": [
      {"targetRef":"account:401k","externalAccountId":"ext-401k","supportedDomains":["balances","holdings"],"domainAuthority":{"balances":10,"holdings":10}},
      {"targetRef":"account:hsa","externalAccountId":"ext-hsa","supportedDomains":["balances"],"domainAuthority":{"balances":10}}
    ]
  }
}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"agg-invest","domain":"balances","targetRef":"account:401k","status":"complete","coveredFrom":"2026-06-01","coveredThrough":"2026-06-30","lastSyncedAt":"2026-06-30T23:00:00Z","effectiveAt":"2026-06-30"}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"agg-invest","domain":"holdings","targetRef":"account:401k","status":"complete","coveredFrom":"2026-06-01","coveredThrough":"2026-06-30","lastSyncedAt":"2026-06-30T23:00:00Z","effectiveAt":"2026-06-30"}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"agg-invest","domain":"balances","targetRef":"account:hsa","status":"complete","coveredFrom":"2026-06-01","coveredThrough":"2026-06-30","lastSyncedAt":"2026-06-30T23:00:00Z","effectiveAt":"2026-06-30"}
JSON

./planfi --db "$db" --json ops save-data-source <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "id": "agg-loans",
    "name": "Synthetic Loan Servicer",
    "kind": "aggregator",
    "providerLabel": "agg-loans",
    "supportedDomains": ["liabilities"],
    "valuationPolicy": "observed",
    "defaultMaxStaleDays": 7,
    "bindings": [{"targetRef":"loan:mortgage","externalAccountId":"ext-mtg","supportedDomains":["liabilities"],"domainAuthority":{"liabilities":10}}]
  }
}
JSON
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "agg-loans",
  "importedAt": "2026-06-30T22:05:00Z",
  "effectiveAt": "2026-06-30",
  "liabilityBalances": [
    {"externalRecordId":"mtg-2026-06-30","targetRef":"loan:mortgage","effectiveDate":"2026-06-30","observedAt":"2026-06-30T22:00:00Z","remainingBalance":{"currency":"USD","amount":"250000.00"},"escrowBalance":{"currency":"USD","amount":"1000.00"}}
  ]
}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"agg-loans","domain":"liabilities","targetRef":"loan:mortgage","status":"complete","coveredFrom":"2026-06-01","coveredThrough":"2026-06-30","lastSyncedAt":"2026-06-30T23:00:00Z","effectiveAt":"2026-06-30"}
JSON

./planfi --db "$db" --json ops save-data-source <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "id": "payroll-gusto",
    "name": "Synthetic Payroll Feed",
    "kind": "statement_file",
    "providerLabel": "payroll-gusto",
    "supportedDomains": ["payroll"],
    "valuationPolicy": "observed",
    "defaultMaxStaleDays": 7,
    "bindings": [{"targetRef":"entity:alex","externalAccountId":"emp-alex","supportedDomains":["payroll"],"domainAuthority":{"payroll":10}}]
  }
}
JSON
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "payroll-gusto",
  "importedAt": "2026-06-05T14:05:00Z",
  "effectiveAt": "2026-06-05",
  "payrollObservations": [
    {
      "externalRecordId": "pay-2026-06-05",
      "targetRef": "entity:alex",
      "effectiveDate": "2026-06-05",
      "observedAt": "2026-06-05T14:00:00Z",
      "employer": "Acme Corp",
      "grossPay": {"currency":"USD","amount":"5000.00"},
      "netPay": {"currency":"USD","amount":"3215.48"},
      "federalTaxWithheld": {"currency":"USD","amount":"550.00"},
      "stateTaxWithheld": {"currency":"USD","amount":"200.00"},
      "socialSecurityTax": {"currency":"USD","amount":"310.00"},
      "medicareTax": {"currency":"USD","amount":"72.50"},
      "preTaxRetirement": {"currency":"USD","amount":"400.00"},
      "hsaContribution": {"currency":"USD","amount":"100.00"},
      "healthInsurance": {"currency":"USD","amount":"152.02"}
    }
  ]
}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"payroll-gusto","domain":"payroll","targetRef":"entity:alex","status":"complete","coveredFrom":"2026-06-01","coveredThrough":"2026-06-30","lastSyncedAt":"2026-06-30T23:00:00Z","effectiveAt":"2026-06-30"}
JSON
./planfi --db "$db" --json ops reconcile-month <<'JSON'
{"month":"2026-06","actual":{"currency":"USD","amount":"11517.65"}}
JSON

# Seed one unrelated manual C6 exception to prove reconcile-household never touches it.
./planfi --db "$db" --json ops save-exception-state <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"fingerprint":"manual:beneficiary-check","status":"open","note":"Verify primary beneficiary","updatedBy":"alex"}}
JSON

# 2. Before binding account:vanguard-taxable, completeness reports missing_coverage.
#    Opt-in C7 requireFinancialCompleteness blocks close-month, while legacy 6-gate stays ready.
./planfi --db "$db" --json ops assess-financial-completeness <<'JSON'
{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}
JSON
./planfi --db "$db" --json ops monthly-close-status <<'JSON'
{"month":"2026-06","asOf":"2026-07-02","requireFinancialCompleteness":true}
JSON
if ./planfi --db "$db" --json ops close-month <<'JSON' >/dev/null
{"month":"2026-06","asOf":"2026-07-02","requireFinancialCompleteness":true}
JSON
then
  exit 1
fi

# Running reconcile-household opens a managed recon:missing_sync_coverage exception in C6 ExceptionState
# while applying unambiguous card/brokerage/payroll links and the Whole Foods merchant rule.
./planfi --db "$db" --json ops preview-household-reconciliation <<'JSON'
{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}
JSON
./planfi --db "$db" --json ops reconcile-household <<'JSON'
{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}
JSON

# 3. Bind account:vanguard-taxable and record SyncCoverage -> re-running reconcile-household
#    auto-resolves the managed missing_sync_coverage exception, leaves manual:beneficiary-check open,
#    and reaches complete_reconciled across all 8 domains.
./planfi --db "$db" --json ops save-data-source <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "expectedRevision": "1",
  "payload": {
    "id": "agg-invest",
    "name": "Synthetic Investment Aggregator",
    "kind": "aggregator",
    "providerLabel": "agg-invest",
    "supportedDomains": ["balances", "holdings"],
    "valuationPolicy": "observed",
    "defaultMaxStaleDays": 7,
    "bindings": [
      {"targetRef":"account:401k","externalAccountId":"ext-401k","supportedDomains":["balances","holdings"],"domainAuthority":{"balances":10,"holdings":10}},
      {"targetRef":"account:hsa","externalAccountId":"ext-hsa","supportedDomains":["balances"],"domainAuthority":{"balances":10}},
      {"targetRef":"account:vanguard-taxable","externalAccountId":"ext-vg","supportedDomains":["balances","holdings"],"domainAuthority":{"balances":10,"holdings":10}}
    ]
  }
}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"agg-invest","domain":"balances","targetRef":"account:vanguard-taxable","status":"complete","coveredFrom":"2026-06-01","coveredThrough":"2026-06-30","lastSyncedAt":"2026-06-30T23:00:00Z","effectiveAt":"2026-06-30"}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"agg-invest","domain":"holdings","targetRef":"account:vanguard-taxable","status":"complete","coveredFrom":"2026-06-01","coveredThrough":"2026-06-30","lastSyncedAt":"2026-06-30T23:00:00Z","effectiveAt":"2026-06-30"}
JSON

./planfi --db "$db" --json ops reconcile-household <<'JSON'
{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}
JSON
# Immediate repeat run is strictly idempotent (zero mutations, unchanged OverallDigest).
./planfi --db "$db" --json ops reconcile-household <<'JSON'
{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}
JSON
./planfi --db "$db" --json ops get-exception-state <<'JSON'
{"fingerprint":"manual:beneficiary-check"}
JSON

# 4. Verify exact-cent zero-double-counting across Budget, NetWorthBridge, and BankJournal.
./planfi --db "$db" --json ops budget-month <<'JSON'
{"month":"2026-06"}
JSON
./planfi --db "$db" --json ops net-worth-bridge <<'JSON'
{"fromDate":"2026-05-31","toDate":"2026-06-30"}
JSON
./planfi --db "$db" --json ops export-bank-journal <<'JSON'
{"destination":"checking","opening":{"date":"2026-06-01","amount":{"currency":"USD","amount":"10000.00"}},"through":"2026-06-30","bankClose":{"currency":"USD","amount":"11517.65"}}
JSON

# 5. Close 2026-06 with the opt-in 7th financial_completeness gate, then verify
#    closed-month immutability (closedMonthsProtected: ["2026-06"]).
./planfi --db "$db" --json ops close-month <<'JSON'
{"month":"2026-06","asOf":"2026-07-02","requireFinancialCompleteness":true}
JSON
./planfi --db "$db" --json ops reconcile-household <<'JSON'
{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}
JSON
./planfi --db "$db" --json ops monthly-close-status <<'JSON'
{"month":"2026-06","asOf":"2026-07-02"}
JSON

# 6. Verify default read-only planfi mcp permits assess-financial-completeness and
#    preview-household-reconciliation while blocking reconcile-household with write_not_permitted.
./planfi --db "$db" mcp <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"close","includeWriteOps":true}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"assess-financial-completeness","request":{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"preview-household-reconciliation","request":{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"reconcile-household","request":{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}}}}
JSONL
```

## Key expected results

| Step | Operation | Expected outcome |
| --- | --- | --- |
| Unbound brokerage coverage | `assess-financial-completeness` | `status: "missing_coverage"`, `closeReady: false`, `missingCoverageRefs: ["account:vanguard-taxable"]`. |
| Opt-in C7 close gate (blocked) | `monthly-close-status` / `close-month` (`requireFinancialCompleteness: true`) | 7 gates (`gates[6].code: "financial_completeness"`, `status: "fail"`, `blocking: true`), `canClose: false`, `close-month` fails with `invalid_input` naming `financial_completeness`. |
| First reconciliation pass | `preview-household-reconciliation` & `reconcile-household` | Preview performs 0 writes; commit pairs 1 card transfer (`Visa Payment`), links 2 `CrossAccountLink` postings (brokerage contribution + payroll net deposit), matches 401(k)/HSA payroll flows, applies 1 merchant rule (`rule-groceries`), and opens 1 C6 `missing_sync_coverage` exception. |
| Auto-resolution after binding Vanguard | `reconcile-household` | `exceptionsAutoResolved: 1` (`status: "resolved"`, `financial.autoResolved: true`), `completeness.status: "complete_reconciled"`, `strictReconciled: true`; immediate repeat run performs 0 mutations; `manual:beneficiary-check` remains `open` at `revision: "1"`. |
| Zero double-counting conservation | `budget-month` / `net-worth-bridge` / `export-bank-journal` | Budget: `income: $3,215.48`, `expenses: $247.83`, `transfers: -$1,450.00`, `netChange: +$1,517.65`, `closing: $11,517.65`; `NetWorthBridge`: `reconciledToCent: true`, `netCashSavings: $3,467.65`, `unexplainedResidual: $0.00`; `BankJournal`: balanced with `Equity:Clearing:Transfers`. |
| Opt-in 7-gate close & closed-month protection | `close-month` / `reconcile-household` | `close-month` commits revision-1 `MonthlyClose` with 7 gates (`financial_completeness: pass`) and `completenessSummary`; subsequent `reconcile-household` reports `closedMonthsProtected: ["2026-06"]` and `changedSinceClose: false`. |
| Read-only MCP enforcement | `planfi mcp` | `close` catalog lists 7 ops (`assess-financial-completeness` and `preview-household-reconciliation` `permitted: true`; `reconcile-household` and `close-month` `permitted: false`); running `reconcile-household` returns `isError: true` with `code: "write_not_permitted"`. |

See [close operations reference](../operations.md#close), [deposit and cross-account reconciliation](../bank-reconciliation.md#whole-household-cross-account-reconciliation), and [household data sources](../data-sources.md#household-financial-data-sources-and-normalized-ingestion).
