# Run an autonomous monthly close, standing authorization, and immutable restatement offline

This walkthrough creates a temporary synthetic SQLite household offline and exercises the complete A3 standing-authorization, autonomous monthly close, and immutable restatement workflow (`ADR-0007`): configuring a singleton `ClosePolicy` with offline IANA `America/New_York` cutoffs (`ops save-close-policy`, `ops get-close-policy`), granting and narrowing a per-class `StandingAuthorization` (`ops save-standing-authorization`, `ops get-standing-authorization`, `ops list-standing-authorizations`, `ops evaluate-authorization`), running single-shot pull-based `ops run-autonomous-cycle` under the host-scoped `--standing-auth-actor` + `--standing-auth-as-of` cooperative write fence (verifying the `2026-06-02T01:30:00Z` -> `2026-06-01` `not_yet_eligible` boundary, exact-cent `$98,765.44` zero-touch Rev 1 close at `2026-06-02T04:00:00Z`, and idempotent zero-write re-runs), previewing and committing an immutable Rev 2 restatement (`ops preview-restatement`, `ops restate-month`, `ops monthly-close-summary`), blocking evidence-minting (`record-sync-coverage`) over both scoped CLI and `planfi mcp --standing-auth --actor`, and terminally revoking the grant (`ops revoke-standing-authorization`) and archiving the policy (`ops archive-close-policy`).

```sh
set -eu
db="$(mktemp -d)/autonomous-close.sqlite"

# 1. Seed a synthetic May 2026 household ($12,345.67 checking + $87,654.33 brokerage - $1,234.56 card = $98,765.44).
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"entity-alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops set-opening-cash <<'JSON'
{"date":"2026-05-01","amount":{"currency":"USD","amount":"12345.67"}}
JSON
./planfi --db "$db" --json ops reconcile-month <<'JSON'
{"month":"2026-05","actual":{"currency":"USD","amount":"12345.67"}}
JSON

./planfi --db "$db" --json ops import-bank-statement <<'JSON'
{
  "bankId": "100",
  "accountId": "chk-001",
  "destination": "checking",
  "csvMapping": {
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount",
    "referenceColumn": "Ref"
  },
  "statement": "Date,Payee,Amount,Ref\n2026-05-15,Payroll Deposit,12345.67,PAY-202605\n"
}
JSON
./planfi --db "$db" --json ops finish-bank-reconciliation <<'JSON'
{
  "destination": "checking",
  "date": "2026-05-31",
  "opening": {"date": "2026-05-01", "amount": {"currency": "USD", "amount": "0.00"}},
  "bankClose": {"currency": "USD", "amount": "12345.67"}
}
JSON

./planfi --db "$db" --json ops save-card <<'JSON'
{"id":"visa","name":"Primary Visa","closingDay":25,"paymentDay":20}
JSON
./planfi --db "$db" --json ops save-card-statement <<'JSON'
{"cardId":"visa","paymentMonth":"2026-06","amount":{"currency":"USD","amount":"1234.56"}}
JSON
./planfi --db "$db" --json ops import-bank-statement <<'JSON'
{
  "bankId": "200",
  "accountId": "visa-001",
  "destination": "visa",
  "csvMapping": {
    "accountType": "credit-card",
    "currency": "USD",
    "dateFormat": "YYYY-MM-DD",
    "dateColumn": "Date",
    "payeeColumn": "Payee",
    "amountColumn": "Amount",
    "referenceColumn": "Ref"
  },
  "statement": "Date,Payee,Amount,Ref\n2026-05-20,Grocery Market,-1234.56,VISA-202605\n"
}
JSON
./planfi --db "$db" --json ops finish-bank-reconciliation <<'JSON'
{
  "destination": "visa",
  "date": "2026-05-31",
  "opening": {"date": "2026-05-01", "amount": {"currency": "USD", "amount": "0.00"}},
  "bankClose": {"currency": "USD", "amount": "-1234.56"}
}
JSON

./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "account": {
    "id": "brok-1",
    "name": "Primary Brokerage",
    "owners": ["Alex"],
    "institution": "Vanguard",
    "kind": "brokerage",
    "asOf": "2026-05-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "87654.33"}},
    "holdings": [
      {"name": "Vanguard Total Stock ETF", "symbol": "VTI", "value": {"currency": "USD", "amount": "80000.00"}, "assetClass": "us_equity"},
      {"name": "Settlement Cash", "value": {"currency": "USD", "amount": "7654.33"}, "assetClass": "cash"}
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-quotes <<'JSON'
{"items":[{"symbol":"VTI","price":{"currency":"USD","amount":"250.00"},"asOf":"2026-05-29T20:00:00Z","source":"synthetic"}]}
JSON

# Human/unscoped operator establishes DataSource bindings and May SyncCoverage (never mintable by scoped agents).
./planfi --db "$db" --json ops save-data-source <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "src-f1",
    "name": "F1 Aggregator",
    "kind": "aggregator",
    "supportedDomains": ["transactions", "holdings"],
    "valuationPolicy": "observed",
    "bindings": [
      {"targetRef": "bank:checking", "bankAccountKind": "deposit", "externalAccountId": "chk", "supportedDomains": ["transactions"], "domainAuthority": {"transactions": 10}},
      {"targetRef": "card:visa", "externalAccountId": "visa", "supportedDomains": ["transactions"], "domainAuthority": {"transactions": 10}},
      {"targetRef": "account:brok-1", "externalAccountId": "brok", "supportedDomains": ["holdings"], "domainAuthority": {"holdings": 10}}
    ]
  }
}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"src-f1","domain":"transactions","targetRef":"bank:checking","status":"complete","coveredFrom":"2026-05-01","coveredThrough":"2026-05-31","lastSyncedAt":"2026-05-31T23:30:00Z","effectiveAt":"2026-05-31"}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"src-f1","domain":"transactions","targetRef":"card:visa","status":"complete","coveredFrom":"2026-05-01","coveredThrough":"2026-05-31","lastSyncedAt":"2026-05-31T23:30:00Z","effectiveAt":"2026-05-31"}
JSON
./planfi --db "$db" --json ops record-sync-coverage <<'JSON'
{"sourceId":"src-f1","domain":"holdings","targetRef":"account:brok-1","status":"complete","coveredFrom":"2026-05-01","coveredThrough":"2026-05-31","lastSyncedAt":"2026-05-31T23:30:00Z","effectiveAt":"2026-05-31"}
JSON

# 2. Configure singleton ClosePolicy (America/New_York, day 2 eligible, day 5 target, day 10 escalation)
#    and StandingAuthorization grant with per-class limits.
./planfi --db "$db" --json ops save-close-policy <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "reportingTimezone": "America/New_York",
    "earliestEligibleDay": 2,
    "targetCloseDay": 5,
    "escalationDay": 10,
    "requireFinancialCompleteness": true,
    "allowAuthorizedExceptions": true,
    "quoteMaxAgeDays": 7
  }
}
JSON
./planfi --db "$db" --json ops get-close-policy <<'JSON'
{"asOf":"2026-06-02"}
JSON

./planfi --db "$db" --json ops save-standing-authorization <<'JSON'
{
  "effectiveAt": "2026-04-01",
  "payload": {
    "id": "auth-closer-2026",
    "title": "Autonomous Monthly Close & Immaterial Restatement Grant",
    "authorizedActors": ["agent:closer"],
    "limits": {
      "monthly_close": {},
      "reconciliation_exception_sync": {},
      "immaterial_restatement": {
        "single": {"currency": "USD", "amount": "50.00"},
        "cumulative": {"currency": "USD", "amount": "75.00"}
      }
    },
    "requiredEvidence": {},
    "cumulativePeriod": "monthly",
    "effectiveFrom": "2026-04-01",
    "expiresAt": "2026-12-31",
    "prohibitedActions": [
      "external_money_movement",
      "institution_beneficiary_change",
      "legal_arrangement_change",
      "mutate_beneficiaries",
      "mutate_close_policy",
      "mutate_estate_instrument",
      "mutate_household_entity",
      "mutate_household_mandate",
      "mutate_ownership_edge",
      "mutate_standing_authorization",
      "mutate_strategic_plan",
      "securities_trade_execution"
    ],
    "approvedBy": ["entity-alex"]
  }
}
JSON
./planfi --db "$db" --json ops get-standing-authorization <<'JSON'
{"id":"auth-closer-2026","asOf":"2026-06-02"}
JSON
./planfi --db "$db" --json ops list-standing-authorizations <<'JSON'
{"actorId":"agent:closer","operationClass":"monthly_close","asOf":"2026-06-02"}
JSON
./planfi --db "$db" --json ops evaluate-authorization <<'JSON'
{"grantId":"auth-closer-2026","actorId":"agent:closer","operationClass":"immaterial_restatement","asOf":"2026-06-05","impact":{"status":"known","value":{"currency":"USD","amount":"-50.00"}}}
JSON

# 3. Single-shot run-autonomous-cycle under host-scoped --standing-auth-actor + --standing-auth-as-of:
#    2026-06-02T01:30:00Z resolves to 2026-06-01 in America/New_York -> not_yet_eligible, zero writes.
./planfi --db "$db" --json --standing-auth-actor agent:closer --standing-auth-as-of 2026-06-02T01:30:00Z ops run-autonomous-cycle <<'JSON'
{"month":"2026-05","dryRun":false,"standingAuth":{"grantId":"auth-closer-2026","actorId":"agent:closer"}}
JSON

#    2026-06-02T04:00:00Z resolves to 2026-06-02 in America/New_York -> closes Rev 1 at exact $98,765.44 (sloStatus: met).
./planfi --db "$db" --json --standing-auth-actor agent:closer --standing-auth-as-of 2026-06-02T04:00:00Z ops run-autonomous-cycle <<'JSON'
{"month":"2026-05","dryRun":false,"standingAuth":{"grantId":"auth-closer-2026","actorId":"agent:closer"}}
JSON

#    Immediate re-run is idempotent: skipped_idempotent with writesPerformed: false.
./planfi --db "$db" --json --standing-auth-actor agent:closer --standing-auth-as-of 2026-06-02T04:00:00Z ops run-autonomous-cycle <<'JSON'
{"month":"2026-05","dryRun":false,"standingAuth":{"grantId":"auth-closer-2026","actorId":"agent:closer"}}
JSON

# 4. Late-arriving -$40.00 brokerage fee arrives after close: preview-restatement -> atomic Rev 2 restate-month -> monthly-close-summary.
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "revision": "1",
  "account": {
    "id": "brok-1",
    "name": "Primary Brokerage",
    "owners": ["Alex"],
    "institution": "Vanguard",
    "kind": "brokerage",
    "asOf": "2026-05-31",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "87614.33"}},
    "holdings": [
      {"name": "Vanguard Total Stock ETF", "symbol": "VTI", "value": {"currency": "USD", "amount": "80000.00"}, "assetClass": "us_equity"},
      {"name": "Settlement Cash", "value": {"currency": "USD", "amount": "7614.33"}, "assetClass": "cash"}
    ]
  }
}
JSON

preview_json="$(./planfi --db "$db" --json --standing-auth-actor agent:closer --standing-auth-as-of 2026-06-03T15:00:00Z ops preview-restatement <<'JSON'
{"month":"2026-05","standingAuth":{"grantId":"auth-closer-2026","actorId":"agent:closer"}}
JSON
)"
snap_digest="$(printf '%s' "$preview_json" | sed -n 's/.*"householdStateDigest":"\([^"]*\)".*/\1/p')"

./planfi --db "$db" --json --standing-auth-actor agent:closer --standing-auth-as-of 2026-06-03T15:00:00Z ops restate-month <<JSON
{
  "month": "2026-05",
  "expectedRevision": "1",
  "reason": "Late -40.00 USD brokerage fee posted after May close",
  "cascadeSubsequent": true,
  "standingAuth": {
    "grantId": "auth-closer-2026",
    "actorId": "agent:closer",
    "expectedSnapshotDigest": "$snap_digest",
    "idempotencyKey": "may-restate-40"
  }
}
JSON

./planfi --db "$db" --json ops monthly-close-summary <<'JSON'
{"month":"2026-05","asOfInstant":"2026-06-03T15:00:00Z","deadlineWindowDays":30}
JSON

# 5. Evidence-minting is permanently blocked under standing authorization (both scoped CLI and MCP).
if ./planfi --db "$db" --json --standing-auth-actor agent:closer --standing-auth-as-of 2026-06-03 ops record-sync-coverage <<'JSON' >/dev/null 2>&1
{"sourceId":"src-f1","domain":"transactions","targetRef":"bank:checking","status":"complete","coveredFrom":"2026-05-01","coveredThrough":"2026-05-31","lastSyncedAt":"2026-05-31T23:30:00Z","effectiveAt":"2026-05-31"}
JSON
then
  exit 1
fi

#    MCP --standing-auth --actor enforces Layer 1 registry gating and Layer 2 host-scoped execution.
./planfi --db "$db" mcp --standing-auth --actor agent:closer --standing-auth-as-of 2026-06-03T15:00:00Z <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"run-autonomous-cycle","request":{"month":"2026-05","dryRun":true}}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"record-sync-coverage","request":{"sourceId":"src-f1","domain":"transactions","targetRef":"bank:checking","status":"complete","coveredFrom":"2026-05-01","coveredThrough":"2026-05-31","lastSyncedAt":"2026-05-31T23:30:00Z","effectiveAt":"2026-05-31"}}}}
JSONL

# 6. Terminally revoke the standing authorization and archive the close policy as an unscoped operator.
./planfi --db "$db" --json ops revoke-standing-authorization <<'JSON'
{"id":"auth-closer-2026","expectedRevision":"1","revokedAt":"2026-06-04T12:00:00Z","revokedBy":"entity-alex","revocationReason":"End of walkthrough","effectiveAt":"2026-06-04"}
JSON
./planfi --db "$db" --json ops archive-close-policy <<'JSON'
{"effectiveAt":"2026-06-04","expectedRevision":"1"}
JSON
```

## What to verify in the output

- **Instant-cutoff boundary (`2026-06-02T01:30:00Z` vs. `2026-06-02T04:00:00Z`):** The first `run-autonomous-cycle` resolves to `2026-06-01` in `America/New_York` (`sloStatus: "not_yet_eligible"`, `writesPerformed: false`), while the second resolves to `2026-06-02`, writes immutable Rev `1` at `closingNetWorth: "$98,765.44"` (`sloStatus: "met"`, `actionRequired: false`), and the immediate re-run returns `skipped_idempotent` with `writesPerformed: false` and identical `snapshotDigest`.
- **Immutable Rev 2 restatement:** After posting the late `-$40.00` fee, `preview-restatement` reports `aggregateMaterialityImpact: "$40.00"` (`<= $50.00` single cap), `restate-month` atomically writes Rev `2` while leaving Rev `1` byte-identical, and `monthly-close-summary` reports `closeRevision: "2"` and `closingNetWorth: "$98,725.44"`.
- **Cooperative write fence & total evidence-minting block:** Both scoped CLI (`--standing-auth-actor` + `--standing-auth-as-of`) and `planfi mcp --standing-auth --actor` permit `run-autonomous-cycle` (`dryRun: true` strictly `mode=ro`) while denying `record-sync-coverage` with `write_not_permitted` (`prohibited_evidence_minting`) before DB write open.
- **Host trust boundary:** `actorId`, `approvedBy`, `revokedBy`, and the supplied evaluation clock remain host-owned responsibilities; PlanFi enforces the cooperative write fence strictly within the scoped process or `*planning.Household` handle.
