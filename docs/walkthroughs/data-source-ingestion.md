# Register financial data sources, track sync coverage, and ingest normalized batches offline

This walkthrough creates a temporary synthetic SQLite household offline and exercises the complete A1 `sources` workflow: registering versioned `DataSource` bindings with per-domain authority precedence and credential hygiene (`ops save-data-source`, `ops get-data-source`, `ops list-data-sources`, `ops archive-data-source`), running `dryRun` and atomic `ingest-normalized-batch` across pending-to-posted bank settlement, hold expiry, conflict rollback, multi-source corroboration/conflict, out-of-order valuations, payroll exact-cent conservation, and observed `$0.00` card statements, recording coalesced `SyncCoverage` watermarks and evaluating 8-state freshness and gap detection (`ops record-sync-coverage`, `ops assess-source-coverage`), and verifying 21-domain `audit-log` parity and default read-only `planfi mcp` write gating.

```sh
set -eu
db="$(mktemp -d)/data-sources.sqlite"

# 1. Seed a synthetic household: person-alex, reconciled bank:checking-1 ($2,000.00),
#    card:card-zero, and account:vanguard-taxable ($10,000.00).
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"person-alex","kind":"person","displayName":"Alex Example"}}
JSON
./planfi --db "$db" --json ops set-opening-cash <<'JSON'
{"date":"2026-06-01","amount":{"currency":"USD","amount":"2000.00"}}
JSON
./planfi --db "$db" --json ops import-bank-statement <<'JSON'
{
  "bankId": "CHASE-OFX",
  "accountId": "CHK-0001",
  "destination": "checking-1",
  "statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD<BANKACCTFROM><BANKID>CHASE-OFX<ACCTID>CHK-0001<ACCTTYPE>CHECKING</BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>CREDIT<DTPOSTED>20260531<TRNAMT>2000.00<FITID>OPEN-20260531<NAME>OPENING DEPOSIT</STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>"
}
JSON
./planfi --db "$db" --json ops finish-bank-reconciliation <<'JSON'
{"destination":"checking-1","date":"2026-06-01","opening":{"date":"2026-05-01","amount":{"currency":"USD","amount":"0.00"}},"bankClose":{"currency":"USD","amount":"2000.00"}}
JSON
./planfi --db "$db" --json ops save-card <<'JSON'
{"id":"card-zero","name":"Zero Balance Card","closingDay":25,"paymentDay":20}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "account": {
    "id": "vanguard-taxable",
    "name": "Vanguard Taxable",
    "owners": ["Alex"],
    "institution": "Vanguard",
    "kind": "brokerage",
    "asOf": "2026-06-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "10000.00"}}
  }
}
JSON

# 2. Register versioned DataSources with strict per-domain authority ranks.
#    Credential-bearing URLs or tokens fail closed with invalid_input and zero secret echo.
./planfi --db "$db" --json ops save-data-source <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "actorEntityId": "person-alex",
  "payload": {
    "id": "chase-agg",
    "name": "Synthetic Chase Aggregator",
    "kind": "aggregator",
    "providerLabel": "synthetic-agg",
    "supportedDomains": ["balances", "transactions"],
    "valuationPolicy": "observed",
    "defaultMaxStaleDays": 7,
    "bindings": [
      {
        "targetRef": "bank:checking-1",
        "externalAccountId": "ext-chk-0001",
        "bankAccountKind": "deposit",
        "bankId": "CHASE-OFX",
        "supportedDomains": ["balances", "transactions"],
        "domainAuthority": {"balances": 20, "transactions": 20},
        "maxStaleDays": 3
      }
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-data-source <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "actorEntityId": "person-alex",
  "payload": {
    "id": "vanguard-stmt",
    "name": "Vanguard Statement File",
    "kind": "statement_file",
    "providerLabel": "vanguard-stmt",
    "supportedDomains": ["balances", "holdings", "transactions"],
    "valuationPolicy": "observed",
    "defaultMaxStaleDays": 31,
    "bindings": [
      {
        "targetRef": "account:vanguard-taxable",
        "externalAccountId": "vg-001",
        "supportedDomains": ["balances", "holdings", "transactions"],
        "domainAuthority": {"balances": 10, "holdings": 10, "transactions": 10},
        "maxStaleDays": 31
      }
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-data-source <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "actorEntityId": "person-alex",
  "payload": {
    "id": "agg-feed",
    "name": "Secondary Aggregator Feed",
    "kind": "aggregator",
    "providerLabel": "synthetic-agg",
    "supportedDomains": ["balances", "holdings"],
    "valuationPolicy": "observed",
    "bindings": [
      {
        "targetRef": "account:vanguard-taxable",
        "externalAccountId": "agg-vg-001",
        "supportedDomains": ["balances", "holdings"],
        "domainAuthority": {"balances": 20, "holdings": 20}
      }
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-data-source <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "actorEntityId": "person-alex",
  "payload": {
    "id": "payroll-and-stmt",
    "name": "Payroll and Card Statement Feed",
    "kind": "statement_file",
    "providerLabel": "synthetic-payroll",
    "supportedDomains": ["payroll", "statements"],
    "valuationPolicy": "observed",
    "bindings": [
      {
        "targetRef": "entity:person-alex",
        "externalAccountId": "emp-alex-01",
        "supportedDomains": ["payroll"],
        "domainAuthority": {"payroll": 10}
      },
      {
        "targetRef": "card:card-zero",
        "externalAccountId": "card-zero-01",
        "supportedDomains": ["statements"],
        "domainAuthority": {"statements": 10}
      }
    ]
  }
}
JSON

# Inspect active sources by ID and filter.
./planfi --db "$db" --json ops get-data-source <<'JSON'
{"id":"chase-agg"}
JSON
./planfi --db "$db" --json ops list-data-sources <<'JSON'
{"targetRef":"account:vanguard-taxable","domain":"balances"}
JSON

# Credential-bearing notes fail closed with invalid_input (never echoed).
if ./planfi --db "$db" --json ops save-data-source <<'JSON' >/dev/null
{"effectiveAt":"2026-06-01","payload":{"id":"bad-secret","name":"Bad","kind":"aggregator","notes":"https://u:p@bridge.example/simplefin","supportedDomains":["transactions"],"valuationPolicy":"observed"}}
JSON
then
  exit 1
fi

# 3. Case 1A: dryRun writes zero bytes; pending authorizations stay outside settled cash
#    until promoted to posted (-$61.25 tip settlement) and hold expires -> settled $1,938.75.
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "chase-agg",
  "dryRun": true,
  "importedAt": "2026-06-10T12:00:00Z",
  "effectiveAt": "2026-06-10",
  "bankTransactions": [
    {"externalRecordId":"ext-pend-1","targetRef":"bank:checking-1","status":"pending","effectiveDate":"2026-06-10","amount":{"currency":"USD","amount":"-50.00"},"payee":"BISTRO ALPHA","observedAt":"2026-06-10T11:55:00Z"},
    {"externalRecordId":"ext-pend-2","targetRef":"bank:checking-1","status":"pending","effectiveDate":"2026-06-10","amount":{"currency":"USD","amount":"-250.00"},"payee":"GRAND HOTEL HOLD","observedAt":"2026-06-10T11:55:00Z"}
  ]
}
JSON
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "chase-agg",
  "dryRun": false,
  "importedAt": "2026-06-10T12:00:00Z",
  "effectiveAt": "2026-06-10",
  "bankTransactions": [
    {"externalRecordId":"ext-pend-1","targetRef":"bank:checking-1","status":"pending","effectiveDate":"2026-06-10","amount":{"currency":"USD","amount":"-50.00"},"payee":"BISTRO ALPHA","observedAt":"2026-06-10T11:55:00Z"},
    {"externalRecordId":"ext-pend-2","targetRef":"bank:checking-1","status":"pending","effectiveDate":"2026-06-10","amount":{"currency":"USD","amount":"-250.00"},"payee":"GRAND HOTEL HOLD","observedAt":"2026-06-10T11:55:00Z"}
  ]
}
JSON

# Settled cash remains $2,000.00 while pendingCount=2 and pendingNetAmount=-$300.00.
./planfi --db "$db" --json ops preview-bank-reconciliation <<'JSON'
{"destination":"checking-1","date":"2026-06-11","bankClose":{"currency":"USD","amount":"2000.00"}}
JSON

# Promote ext-pend-1 to posted -$61.25 (tip) and expire ext-pend-2 -> settled $1,938.75.
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "chase-agg",
  "importedAt": "2026-06-12T12:00:00Z",
  "effectiveAt": "2026-06-12",
  "bankTransactions": [
    {"externalRecordId":"ext-post-1","targetRef":"bank:checking-1","status":"posted","replacesPendingExternalId":"ext-pend-1","effectiveDate":"2026-06-12","authorizedDate":"2026-06-10","amount":{"currency":"USD","amount":"-61.25"},"payee":"BISTRO ALPHA","observedAt":"2026-06-12T11:55:00Z"},
    {"externalRecordId":"ext-pend-2","targetRef":"bank:checking-1","status":"expired","effectiveDate":"2026-06-12","amount":{"currency":"USD","amount":"-250.00"},"payee":"GRAND HOTEL HOLD","observedAt":"2026-06-12T11:55:00Z"}
  ]
}
JSON
./planfi --db "$db" --json ops preview-bank-reconciliation <<'JSON'
{"destination":"checking-1","date":"2026-06-12","bankClose":{"currency":"USD","amount":"1938.75"}}
JSON

# Stale pending replay returns ignored_stale_pending; mutating posted ext-post-1 rolls back atomically.
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "chase-agg",
  "importedAt": "2026-06-13T12:00:00Z",
  "bankTransactions": [
    {"externalRecordId":"ext-pend-1","targetRef":"bank:checking-1","status":"pending","effectiveDate":"2026-06-10","amount":{"currency":"USD","amount":"-50.00"},"payee":"BISTRO ALPHA","observedAt":"2026-06-13T11:55:00Z"}
  ]
}
JSON
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "chase-agg",
  "importedAt": "2026-06-14T12:00:00Z",
  "bankTransactions": [
    {"externalRecordId":"ext-post-1","targetRef":"bank:checking-1","status":"posted","effectiveDate":"2026-06-12","amount":{"currency":"USD","amount":"-62.00"},"payee":"BISTRO ALPHA","observedAt":"2026-06-14T11:55:00Z"}
  ]
}
JSON

# 4. Cases 2A & 2B: no_activity freshness boundary (3 days fresh vs 4 days stale) and
#    partial_failure watermark preservation + disjoint April gap + overlapping backfill coalescing.
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"chase-agg","domain":"transactions","targetRef":"bank:checking-1","status":"no_activity","coveredFrom":"2026-06-01","coveredThrough":"2026-06-10","lastSyncedAt":"2026-06-10T10:00:00Z","newRecordCount":0}
JSON
./planfi --db "$db" --json ops assess-source-coverage <<'JSON'
{"asOf":"2026-06-13","sourceIds":["chase-agg"],"includeUnboundTargets":false}
JSON
./planfi --db "$db" --json ops assess-source-coverage <<'JSON'
{"asOf":"2026-06-14","sourceIds":["chase-agg"],"includeUnboundTargets":false}
JSON

./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"vanguard-stmt","domain":"transactions","targetRef":"account:vanguard-taxable","status":"complete","coveredFrom":"2026-01-01","coveredThrough":"2026-03-31","lastSyncedAt":"2026-04-01T10:00:00Z","newRecordCount":12}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"vanguard-stmt","domain":"transactions","targetRef":"account:vanguard-taxable","status":"partial_failure","failedWindowFrom":"2026-04-01","failedWindowThrough":"2026-04-30","lastSyncedAt":"2026-05-01T10:00:00Z","errorCode":"timeout"}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"vanguard-stmt","domain":"transactions","targetRef":"account:vanguard-taxable","status":"complete","coveredFrom":"2026-05-01","coveredThrough":"2026-06-15","lastSyncedAt":"2026-06-15T12:00:00Z","newRecordCount":5}
JSON
./planfi --db "$db" --json ops assess-source-coverage <<'JSON'
{"asOf":"2026-06-15","windowFrom":"2026-01-01","windowThrough":"2026-06-15","sourceIds":["vanguard-stmt"],"includeUnboundTargets":false}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"vanguard-stmt","domain":"transactions","targetRef":"account:vanguard-taxable","status":"complete","coveredFrom":"2026-03-28","coveredThrough":"2026-05-03","lastSyncedAt":"2026-06-16T08:00:00Z","newRecordCount":3,"allowBackfill":true}
JSON
./planfi --db "$db" --json ops assess-source-coverage <<'JSON'
{"asOf":"2026-06-16","windowFrom":"2026-01-01","windowThrough":"2026-06-15","sourceIds":["vanguard-stmt"],"includeUnboundTargets":false}
JSON

# 5. Cases 3 & 4: multi-source rank 10 vs 20 authority conflict/corroboration, out-of-order
#    valuation suppression, payroll exact-cent conservation, and observed $0.00 card statement.
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "vanguard-stmt",
  "importedAt": "2026-06-30T21:05:00Z",
  "accountValuations": [
    {"externalRecordId":"vg-bal-2026-06-30","targetRef":"account:vanguard-taxable","effectiveDate":"2026-06-30","balance":{"currency":"USD","amount":"10450.25"},"observedAt":"2026-06-30T21:00:00Z"}
  ]
}
JSON
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "agg-feed",
  "importedAt": "2026-06-30T22:05:00Z",
  "accountValuations": [
    {"externalRecordId":"agg-bal-conflict","targetRef":"account:vanguard-taxable","effectiveDate":"2026-06-30","balance":{"currency":"USD","amount":"10449.80"},"observedAt":"2026-06-30T22:00:00Z"}
  ]
}
JSON
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "agg-feed",
  "importedAt": "2026-06-30T22:10:00Z",
  "accountValuations": [
    {"externalRecordId":"agg-bal-corroborate","targetRef":"account:vanguard-taxable","effectiveDate":"2026-06-30","balance":{"currency":"USD","amount":"10450.25"},"observedAt":"2026-06-30T22:05:00Z"},
    {"externalRecordId":"agg-bal-stale","targetRef":"account:vanguard-taxable","effectiveDate":"2026-06-15","balance":{"currency":"USD","amount":"10200.00"},"observedAt":"2026-06-30T22:05:00Z"}
  ]
}
JSON
./planfi --db "$db" --json ops ingest-normalized-batch <<'JSON'
{
  "sourceId": "payroll-and-stmt",
  "importedAt": "2026-06-26T12:05:00Z",
  "cardStatements": [
    {"externalRecordId":"cs-zero-2026-06","targetRef":"card:card-zero","statementCloseDate":"2026-06-25","paymentDate":"2026-07-20","statementBalance":{"currency":"USD","amount":"0.00"},"observedAt":"2026-06-26T12:00:00Z"}
  ],
  "payrollObservations": [
    {"externalRecordId":"pay-2026-06-15","targetRef":"entity:person-alex","effectiveDate":"2026-06-15","employer":"Example Corp","grossPay":{"currency":"USD","amount":"5000.00"},"netPay":{"currency":"USD","amount":"2500.00"},"federalTaxWithheld":{"currency":"USD","amount":"900.00"},"stateTaxWithheld":{"currency":"USD","amount":"300.00"},"socialSecurityTax":{"currency":"USD","amount":"310.00"},"medicareTax":{"currency":"USD","amount":"72.50"},"preTaxRetirement":{"currency":"USD","amount":"600.00"},"hsaContribution":{"currency":"USD","amount":"167.50"},"healthInsurance":{"currency":"USD","amount":"150.00"},"observedAt":"2026-06-15T18:00:00Z"}
  ]
}
JSON

# 6. Inspect 21-domain audit-log, verify storage integrity, archive one source,
#    and confirm default read-only planfi mcp permits reads and ingest-normalized-batch dryRun:true
#    via SQLite mode=ro while blocking mutating writes (including dryRun:false/omitted).
./planfi --db "$db" --json ops audit-log <<'JSON'
{"targetRef":{"domain":"data-source","keyParts":["chase-agg"]},"limit":10}
JSON
./planfi --db "$db" --json ops verify-household <<'JSON'
{}
JSON
./planfi --db "$db" --json ops archive-data-source <<'JSON'
{"id":"agg-feed","effectiveAt":"2026-07-01","expectedRevision":"1","actorEntityId":"person-alex"}
JSON
./planfi --db "$db" mcp <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"sources"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"assess-source-coverage","request":{"asOf":"2026-06-16","sourceIds":["vanguard-stmt"],"includeUnboundTargets":false}}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"chase-agg","dryRun":true,"bankTransactions":[{"externalRecordId":"ext-mcp-dry","targetRef":"bank:checking-1","status":"pending","effectiveDate":"2026-06-16","amount":{"currency":"USD","amount":"-12.50"},"payee":"DRY RUN CAFE","observedAt":"2026-06-16T12:00:00Z"}]}}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"chase-agg","dryRun":false,"bankTransactions":[{"externalRecordId":"ext-mcp-blocked","targetRef":"bank:checking-1","status":"pending","effectiveDate":"2026-06-16","amount":{"currency":"USD","amount":"-12.50"},"payee":"BLOCKED CAFE","observedAt":"2026-06-16T12:00:00Z"}]}}}}
{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-data-source","request":{"effectiveAt":"2026-07-02","payload":{"id":"blocked-src","name":"Blocked","kind":"aggregator","supportedDomains":["transactions"],"valuationPolicy":"observed"}}}}}
JSONL
```

## Key expected results

| Step | Operation | Expected outcome |
| --- | --- | --- |
| Pending segregation (Case 1A) | `preview-bank-reconciliation` (`2026-06-11`) | `status: "balanced"`, `calculated: $2,000.00` — pending authorizations (`-$50.00` + `-$250.00`) never alter settled cash. |
| Tip settlement & hold expiry (Case 1A) | `preview-bank-reconciliation` (`2026-06-12`) | `status: "balanced"`, `calculated: $1,938.75` (`$2,000.00 - $61.25`), `pendingCount: 0`. |
| Stale pending & mutated posted (Case 1A) | `ingest-normalized-batch` | Stale `ext-pend-1` returns `ignored_stale_pending`; mutated `ext-post-1` (`-$62.00`) fails closed (`ready: false`, `applied: false`, `mutated_posted_record`) with zero ledger mutation. |
| Fresh `no_activity` vs `stale` (Case 2A) | `assess-source-coverage` | `asOf: 2026-06-13` (`stalenessDays: 3 == maxStaleDays`): `effectiveStatus: "no_activity"`, `fresh: true`, `ready: true`. `asOf: 2026-06-14` (`stalenessDays: 4`): `effectiveStatus: "stale"`, `fresh: false`, `ready: false`. |
| Disjoint gap & backfill coalescing (Case 2B) | `assess-source-coverage` | Before backfill: `effectiveStatus: "incomplete_history"`, `gaps: [{2026-04-01..2026-04-30}]`. After overlapping backfill `[2026-03-28..2026-05-03]`: single `coveredWindows: [{2026-01-01..2026-06-15}]`, `ready: true`. |
| Multi-source precedence (Case 3) | `ingest-normalized-batch` | Rank 20 `$10,449.80` vs rank 10 `$10,450.25` fails closed (`authority_conflict`); exact-cent `$10,450.25` returns `corroborated`; older `2026-06-15` returns `ignored_stale_observation`. |
| Payroll & observed `$0.00` (Case 4) | `ingest-normalized-batch` | `$5,000.00 - $2,500.00 = $2,500.00` accepted; `$0.00` card statement preserved as known `$0.00`; credential URLs/tokens/BIP-39 phrases rejected with sanitized `invalid_input`. |
| Read-only MCP enforcement | `planfi mcp` | `planfi_ops_catalog` returns 4 ops (`assess-source-coverage`, `get-data-source`, `ingest-normalized-batch` as `action-dependent`, `list-data-sources`); `ingest-normalized-batch` with strict boolean `dryRun: true` succeeds via SQLite `mode=ro` (`dryRun: true`, `applied: false`, `appliedCount: 0`); `ingest-normalized-batch` with `dryRun: false`/omitted/non-boolean and `save-data-source` return `isError: true` with `code: "write_not_permitted"`. |

External Go adapters should validate payloads offline against `planning.ValidateNormalizedBatchOffline` and run the 8-check offline conformance harness `planning.VerifyAdapterContract` before submitting batches through `ops ingest-normalized-batch` (never storing provider credentials or OAuth tokens in household files). See [sources operations reference](../operations.md#sources), [storage schema v21](../storage.md#a1-financial-data-sources-sync-coverage-and-source-records-schema-v21), and [application integration](../integration.md#validate-external-go-adapters-offline-planningverifyadaptercontract).
