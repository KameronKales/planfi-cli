# Stage change proposals, log household decisions, and filter briefs quietly

This walkthrough creates a temporary synthetic SQLite household offline and exercises the complete C6 governance lifecycle: staging a multi-record `ChangeProposal` with deterministic RFC 6901 `diffPreview` (`ops stage-change-proposal`, `preview-change-proposal`, `get-change-proposal`, `list-change-proposals`), verifying fail-closed rejection on invalid `9999`-bps beneficiaries, committing atomically with `proposalId`/`sourceDocId`/`actorEntityId` provenance across the 17-domain `audit-log` (`ops commit-change-proposal`), rejecting an alternate proposal with zero canonical writes (`ops reject-change-proposal`), persisting and verifying `DecisionRecord` execution rules in exact cents across `bank_posting` and `paycheck_actuals` (`ops save-decision-record`, `verify-decision-execution`, `archive-decision-record`), managing `ExceptionState` alert snoozes with `household-opportunity-brief` `quietMode` (preserving cash-overdraft non-suppression and strict `asOf == snoozedUntil` wake-ups), and running a default read-only `planfi mcp` session (2-layer safe proposal staging) vs. `planfi mcp --allow-writes` commit.

```sh
set -eu
db="$(mktemp -d)/governance.sqlite"

# 1. Seed a C1 entity, C2 source document, C5 mandate rev 1 ($25k floor, $500 materiality),
#    and Budget cash/bills/postings for quiet-mode OpportunityBrief and execution verification.
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "id": "doc-2026-review",
    "kind": "statement",
    "title": "2026 Annual Household Review",
    "uri": "file:///demo/2026-annual-review.pdf",
    "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "effectiveDate": "2026-06-01",
    "verifiedAt": "2026-06-01T12:00:00Z",
    "linkedRefs": ["entity:alex"]
  }
}
JSON
./planfi --db "$db" --json ops save-household-mandate <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "actorEntityId": "alex",
  "payload": {
    "cashReserveFloor": {"currency": "USD", "amount": "25000.00"},
    "cashReserveTarget": {"currency": "USD", "amount": "40000.00"},
    "monthlyInvestTarget": {"currency": "USD", "amount": "2500.00"},
    "allocationTargets": [
      {"assetClass": "us_equity", "targetBps": 7000, "bandBps": 500},
      {"assetClass": "bonds", "targetBps": 3000, "bandBps": 300}
    ],
    "maxSingleStockBps": 1000,
    "minUmbrellaCoverageRatioBps": 10000,
    "taxPriorityOrder": ["emergency_cash", "401k_match", "hsa", "taxable_brokerage"],
    "alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
    "familyPriorities": ["Maintain liquid cash reserve floor"]
  }
}
JSON
./planfi --db "$db" --json ops set-opening-cash <<'JSON'
{"date":"2026-06-01","amount":{"currency":"USD","amount":"2199.99"}}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{"entry":{"id":"utility","name":"Utility Bill","kind":"expense","frequency":"once","startDate":"2026-06-10","amount":{"currency":"USD","amount":"100.00"}}}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{"entry":{"id":"insurance","name":"Insurance Bill","kind":"expense","frequency":"once","startDate":"2026-06-12","amount":{"currency":"USD","amount":"100.00"}}}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{"entry":{"id":"rent","name":"Rent Payment","kind":"expense","frequency":"once","startDate":"2026-06-20","amount":{"currency":"USD","amount":"920.00"}}}
JSON
./planfi --db "$db" --json ops import-bank-statement <<'JSON'
{
  "bankId": "synthetic-bank",
  "accountId": "checking",
  "destination": "checking",
  "statement": "Date,Payee,Ref,Amount\n2026-06-10,Utility Bill,u-1,-599.99\n2026-06-12,Insurance Bill,i-1,-600.00\n2026-06-20,Rent Payment,r-1,-920.00\n",
  "csvMapping": {
    "dateColumn": "Date",
    "dateFormat": "YYYY-MM-DD",
    "payeeColumn": "Payee",
    "amountColumn": "Amount",
    "referenceColumn": "Ref",
    "currency": "USD"
  }
}
JSON
```

Next, stage a 2-operation `ChangeProposal` updating `HouseholdMandate` rev `1` and creating umbrella policy `umb-1`, verify fail-closed rejection on an invalid `9999`-bps beneficiary split, commit atomically, verify provenance in the 17-domain `audit-log`, and reject a second proposal with zero canonical changes:

```sh
# 2. Stage a multi-op ChangeProposal and inspect its deterministic RFC 6901 diffPreview.
./planfi --db "$db" --json ops stage-change-proposal <<'JSON'
{
  "id": "prop-2026-01",
  "title": "Raise cash reserve floor and add $2M umbrella policy",
  "summary": "Extracted from 2026 Annual Household Review.",
  "sourceDocumentRefId": "doc-2026-review",
  "proposedBy": "agent:annual-review",
  "effectiveAt": "2026-06-15",
  "operations": [
    {
      "op": "save-household-mandate",
      "targetRef": {"domain": "household-mandate", "keyParts": ["default"]},
      "expectedRevision": "1",
      "payload": {
        "cashReserveFloor": {"currency": "USD", "amount": "30000.00"},
        "cashReserveTarget": {"currency": "USD", "amount": "40000.00"},
        "monthlyInvestTarget": {"currency": "USD", "amount": "2500.00"},
        "allocationTargets": [
          {"assetClass": "us_equity", "targetBps": 7000, "bandBps": 500},
          {"assetClass": "bonds", "targetBps": 3000, "bandBps": 300}
        ],
        "maxSingleStockBps": 1000,
        "minUmbrellaCoverageRatioBps": 10000,
        "taxPriorityOrder": ["emergency_cash", "401k_match", "hsa", "taxable_brokerage"],
        "alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
        "familyPriorities": ["Maintain liquid cash reserve floor"]
      }
    },
    {
      "op": "save-insurance-policy",
      "targetRef": {"domain": "insurance-policy", "keyParts": ["umb-1"]},
      "payload": {
        "id": "umb-1",
        "kind": "umbrella",
        "carrier": "Pacific Mutual",
        "policyNumber": "UMB-2026-001",
        "employerSponsored": false,
        "insuredEntityId": "alex",
        "ownerEntityId": "alex",
        "coverageAmount": {"currency": "USD", "amount": "2000000.00"},
        "deductible": {"currency": "USD", "amount": "0.00"},
        "annualPremium": {"currency": "USD", "amount": "480.00"},
        "renewalDate": "2027-06-15"
      }
    }
  ]
}
JSON
./planfi --db "$db" --json ops preview-change-proposal <<'JSON'
{"proposalId":"prop-2026-01"}
JSON
./planfi --db "$db" --json ops get-change-proposal <<'JSON'
{"id":"prop-2026-01"}
JSON
./planfi --db "$db" --json ops list-change-proposals <<'JSON'
{"status":"pending"}
JSON

# Verify fail-closed staging rejection on 9999-bps beneficiaries (zero rows persisted).
if ./planfi --db "$db" --json ops stage-change-proposal <<'JSON'
{
  "id": "prop-invalid-bps",
  "title": "Invalid 9999-bps beneficiary policy",
  "proposedBy": "agent:annual-review",
  "effectiveAt": "2026-06-15",
  "operations": [
    {
      "op": "save-insurance-policy",
      "targetRef": {"domain": "insurance-policy", "keyParts": ["life-bad"]},
      "payload": {
        "id": "life-bad",
        "kind": "term_life",
        "carrier": "Pacific Mutual",
        "policyNumber": "TERM-BAD",
        "employerSponsored": false,
        "insuredEntityId": "alex",
        "ownerEntityId": "alex",
        "coverageAmount": {"currency": "USD", "amount": "1000000.00"},
        "deductible": {"currency": "USD", "amount": "0.00"},
        "annualPremium": {"currency": "USD", "amount": "600.00"},
        "renewalDate": "2027-06-15",
        "termEndDate": "2040-06-15",
        "beneficiaries": {"primary": [{"entityRef": "entity:alex", "bps": 9999}]}
      }
    }
  ]
}
JSON
then
  echo "Expected PlanFi to reject 9999-bps beneficiaries in ChangeProposal" >&2
  exit 1
fi

# 3. Commit prop-2026-01 atomically and trace stamped provenance in 17-domain audit-log.
./planfi --db "$db" --json ops commit-change-proposal <<'JSON'
{"id":"prop-2026-01","expectedRevision":"1","approvedBy":["alex"],"actorEntityId":"alex","effectiveAt":"2026-06-15"}
JSON
./planfi --db "$db" --json ops audit-log <<'JSON'
{"proposalId":"prop-2026-01"}
JSON

# 4. Stage and reject an alternate proposal (zero canonical mutations).
./planfi --db "$db" --json ops stage-change-proposal <<'JSON'
{
  "id": "prop-reject-01",
  "title": "Optional entity addition to reject",
  "proposedBy": "agent:annual-review",
  "effectiveAt": "2026-06-15",
  "operations": [
    {
      "op": "save-household-entity",
      "targetRef": {"domain": "household-entity", "keyParts": ["jordan"]},
      "payload": {"id": "jordan", "kind": "person", "displayName": "Jordan Rivera"}
    }
  ]
}
JSON
./planfi --db "$db" --json ops reject-change-proposal <<'JSON'
{"id":"prop-reject-01","expectedRevision":"1","rejectedBy":"alex","rejectionReason":"Not needed in Q2","actorEntityId":"alex","effectiveAt":"2026-06-15"}
JSON
```

Now log `DecisionRecord` entries with exact-cent `bank_posting` and `paycheck_actuals` verification rules, run read-only `verify-decision-execution` before and after supplying paycheck observations, manage an `ExceptionState` alert snooze, and run `household-opportunity-brief` in `quietMode`:

```sh
# 5. Record approved decisions and run read-only exact-cent execution verification.
./planfi --db "$db" --json ops save-manual-posting <<'JSON'
{"id":"sweep-june","destination":"checking","date":"2026-06-20","payee":"Vanguard Sweep","amount":{"currency":"USD","amount":"-2490.00"}}
JSON
./planfi --db "$db" --json ops save-decision-record <<'JSON'
{
  "effectiveAt": "2026-06-15",
  "actorEntityId": "alex",
  "payload": {
    "id": "dec-sweep-1",
    "title": "Sweep $2,500 surplus from checking",
    "status": "approved",
    "category": "investing",
    "snapshotDigest": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    "summary": "Transfer $2,500.00 (±$10.00) from checking to brokerage.",
    "rationale": "Deploy surplus cash above reserve floor.",
    "alternatives": [],
    "approvedBy": ["alex"],
    "decidedAt": "2026-06-15",
    "verificationRule": {
      "kind": "bank_posting",
      "windowStart": "2026-06-15",
      "windowEnd": "2026-07-15",
      "expectedAmount": {"currency": "USD", "amount": "2500.00"},
      "tolerance": {"currency": "USD", "amount": "10.00"},
      "matchMode": "single",
      "allowExceed": false,
      "direction": "outflow",
      "destination": "checking"
    }
  }
}
JSON
./planfi --db "$db" --json ops save-decision-record <<'JSON'
{
  "effectiveAt": "2026-07-01",
  "actorEntityId": "alex",
  "payload": {
    "id": "dec-401k-pace",
    "title": "Raise 401(k) deferral to $950/paycheck",
    "status": "approved",
    "category": "retirement",
    "snapshotDigest": "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
    "summary": "Set employee 401(k) deferral to $950.00 per paycheck.",
    "rationale": "Stay on pace for the annual §402(g) limit.",
    "alternatives": [],
    "approvedBy": ["alex"],
    "decidedAt": "2026-07-01",
    "verificationRule": {
      "kind": "paycheck_actuals",
      "windowStart": "2026-07-01",
      "windowEnd": "2026-07-31",
      "expectedAmount": {"currency": "USD", "amount": "950.00"},
      "tolerance": {"currency": "USD", "amount": "0.00"},
      "matchMode": "single",
      "allowExceed": false,
      "earnerId": "alex",
      "metric": "k401_employee_per_paycheck"
    }
  }
}
JSON
./planfi --db "$db" --json ops get-decision-record <<'JSON'
{"id":"dec-sweep-1"}
JSON
./planfi --db "$db" --json ops list-decision-records <<'JSON'
{"status":"approved"}
JSON
# Without paycheckObservations: dec-sweep-1 is verified (-$2,490.00 at exact lower bound),
# while dec-401k-pace reports insufficient_input (missing_paycheck_observation).
./planfi --db "$db" --json ops verify-decision-execution <<'JSON'
{"asOf":"2026-07-15"}
JSON
# Supplying the $950.00 paycheck observation verifies dec-401k-pace with $0.00 variance.
./planfi --db "$db" --json ops verify-decision-execution <<'JSON'
{
  "asOf": "2026-07-15",
  "decisionId": "dec-401k-pace",
  "paycheckObservations": [
    {"earnerId": "alex", "observedDate": "2026-07-10", "metric": "k401_employee_per_paycheck", "amount": {"currency": "USD", "amount": "950.00"}}
  ]
}
JSON

# 6. Snooze an alert via ExceptionState and run OpportunityBrief with quietMode.
./planfi --db "$db" --json ops save-exception-state <<'JSON'
{
  "effectiveAt": "2026-06-15",
  "actorEntityId": "alex",
  "payload": {
    "fingerprint": "bill_variance:changed:insurance:2026-06-12",
    "status": "snoozed",
    "snoozedUntil": "2026-07-01",
    "note": "Annual policy renewal confirmed",
    "updatedBy": "alex"
  }
}
JSON
./planfi --db "$db" --json ops get-exception-state <<'JSON'
{"fingerprint":"bill_variance:changed:insurance:2026-06-12"}
JSON
./planfi --db "$db" --json ops list-exception-states <<'JSON'
{"status":"snoozed"}
JSON
# On 2026-06-30: utility (+$499.99 < $500) is suppressed by materiality, insurance is snoozed,
# and the -$120.00 cash overdraft is NEVER suppressed by materiality.
./planfi --db "$db" --json ops household-opportunity-brief <<'JSON'
{
  "asOf": "2026-06-30",
  "quietMode": true,
  "includeSuppressed": true,
  "cashCalendar": {"reserveFloor": {"currency": "USD", "amount": "0.00"}}
}
JSON
```

Finally, verify the 2-layer MCP safe proposal-staging fence in default read-only `planfi mcp` (where `stage-change-proposal` succeeds while `commit-change-proposal` fails with `write_not_permitted`), commit with `planfi mcp --allow-writes`, inspect `household-state`, and archive a completed decision and exception state:

```sh
# 7. Default read-only MCP session stages prop-mcp-01 via ProposalStagingStore and blocks commit.
./planfi --db "$db" mcp <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"stage-change-proposal","request":{"id":"prop-mcp-01","title":"Stage advisor contact via read-only MCP","proposedBy":"agent:mcp-readonly","effectiveAt":"2026-06-20","operations":[{"op":"save-advisor-contact","targetRef":{"domain":"advisor-contact","keyParts":["cpa-pat"]},"payload":{"id":"cpa-pat","role":"cpa","name":"Pat Chen","firm":"Example Tax Advisory","linkedRefs":["entity:alex"]}}]}}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"commit-change-proposal","request":{"id":"prop-mcp-01","expectedRevision":"1","approvedBy":["alex"],"actorEntityId":"alex","effectiveAt":"2026-06-20"}}}}
JSONL

# 8. Commit prop-mcp-01 with --allow-writes, check household-state, and archive records.
./planfi --db "$db" mcp --allow-writes <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"commit-change-proposal","request":{"id":"prop-mcp-01","expectedRevision":"1","approvedBy":["alex"],"actorEntityId":"alex","effectiveAt":"2026-06-20"}}}}
JSONL

./planfi --db "$db" --json ops household-state <<'JSON'
{}
JSON
./planfi --db "$db" --json ops archive-decision-record <<'JSON'
{"id":"dec-sweep-1","effectiveAt":"2026-07-16","expectedRevision":"1","actorEntityId":"alex"}
JSON
./planfi --db "$db" --json ops archive-exception-state <<'JSON'
{"fingerprint":"bill_variance:changed:insurance:2026-06-12","effectiveAt":"2026-07-02","expectedRevision":"1","actorEntityId":"alex"}
JSON
```

When `prop-2026-01` commits atomically, `ops audit-log` filtered by `proposalId: "prop-2026-01"` returns both canonical C0 revisions stamped with `proposalId`, `sourceDocId`, and `actorEntityId` across all 17 covered domains:

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "entries": [
      {
        "targetRef": {"domain": "household-mandate", "keyParts": ["default"]},
        "revision": "2",
        "status": "active",
        "effectiveAt": "2026-06-15",
        "actorEntityId": "alex",
        "sourceDocId": "doc-2026-review",
        "proposalId": "prop-2026-01"
      },
      {
        "targetRef": {"domain": "insurance-policy", "keyParts": ["umb-1"]},
        "revision": "1",
        "status": "active",
        "effectiveAt": "2026-06-15",
        "actorEntityId": "alex",
        "sourceDocId": "doc-2026-review",
        "proposalId": "prop-2026-01"
      }
    ],
    "coveredDomains": [
      "advisor-contact", "change-proposal", "decision-record", "document-ref",
      "equity-grant", "estate-instrument", "exception-state",
      "household-currency-record", "household-entity", "household-mandate",
      "hsa-receipt", "insurance-policy", "other-asset", "ownership-edge",
      "quote", "real-estate-property", "scenario"
    ]
  }
}
```

**Offline and non-execution limits:** PlanFi stages, previews, commits, and verifies `ChangeProposal`, `DecisionRecord`, and `ExceptionState` records 100% offline. Default read-only `planfi mcp` enforces a 2-layer fence (`cli/mcp.go` + `storage.ProposalStagingStore`) that permits strictly `stage-change-proposal` against `v1/changeproposal` / `v1/changeproposalrev` with zero canonical mutations and refuses to auto-create missing SQLite files. PlanFi never embeds LLM SDKs, never runs background notification daemons, never executes automated brokerage trades or ACH transfers, and never suppresses projected cash overdrafts via `alertMaterialityUsd`.
