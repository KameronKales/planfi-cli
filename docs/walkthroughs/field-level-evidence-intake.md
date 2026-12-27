# Track field-level financial evidence, resolve conflicts, and intake document extractions offline

This walkthrough creates a temporary synthetic SQLite household offline and exercises the complete C11 field-level evidence and document extraction intake lifecycle: staging an external LLM extraction with `modelConfidenceBps: 10000` (`ops intake-document-extraction`) while proving canonical records remain untouched and facts persist as `unverified_extraction`, resolving a 1-cent A1 custodian vs. aggregator conflict (`ops assess-evidence-conflicts`, `ops resolve-evidence-conflict`) with bi-temporal replay (`asOf`), isolating and rejecting an incorrect OCR loan extraction (`ops verify-evidence-ref`), testing partial trust extraction, duplicate idempotency, incremental updates, and `DocumentRef.SHA256` drift (`source_document_changed`), running read-only 6-scope missing-evidence discovery (`ops discover-missing-evidence`) without leaking local URIs or advisor PII, and verifying default read-only `planfi mcp` write gating.

```sh
set -eu
db="$(mktemp -d)/field-level-evidence-intake.sqlite"

# 1. Seed a synthetic household with person entity:alex, policy:term-20y ($1,000,000.00),
#    account:vanguard-taxable bound to A1 DataSources vanguard-stmt (rank 10) and agg-feed (rank 20),
#    loan:mortgage-1 ($312,450.18), estate instrument:trust-1, and verified C2 DocumentRefs.
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"rivera-trust","kind":"trust","displayName":"Rivera Family Trust"}}
JSON
./planfi --db "$db" --json ops save-estate-instrument <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"trust-1","kind":"revocable_trust","subjectRefs":["entity:rivera-trust"],"appointments":[{"role":"grantor","entityRef":"entity:alex","priority":1},{"role":"trustee","entityRef":"entity:alex","priority":1}]}}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"doc-policy-2026","kind":"policy_dec","title":"Term 20y Declarations","uri":"file:///demo/private/PolicyDec-2026.pdf","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","effectiveDate":"2026-06-01","verifiedAt":"2026-06-01T12:00:00Z","linkedRefs":["entity:alex"]}}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{"effectiveAt":"2026-05-31","payload":{"id":"doc-loan-may","kind":"statement","title":"Mortgage Statement May 2026","uri":"file:///demo/private/LoanMay.pdf","sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","effectiveDate":"2026-05-31","verifiedAt":"2026-05-31T12:00:00Z","linkedRefs":["entity:alex"]}}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{"effectiveAt":"2026-06-30","payload":{"id":"doc-loan-june","kind":"statement","title":"Mortgage Statement June 2026","uri":"file:///demo/private/LoanJune.pdf","sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","effectiveDate":"2026-06-30","linkedRefs":["entity:alex"]}}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"doc-trust-1","kind":"trust","title":"Rivera Revocable Trust","uri":"file:///demo/private/Trust-2024.pdf","sha256":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd","effectiveDate":"2026-06-01","verifiedAt":"2026-06-01T12:00:00Z","linkedRefs":["entity:rivera-trust"]}}
JSON
./planfi --db "$db" --json ops save-advisor-contact <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"estate-attorney","role":"estate_attorney","name":"Jordan Counsel","firm":"Rivera Advisory LLP","email":"attorney@example.invalid","phone":"555-0199","linkedRefs":["doc:doc-trust-1","entity:alex"]}}
JSON
./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"term-20y","kind":"term_life","carrier":"Harbor Mutual Life","policyNumber":"TL-2026-1001","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1200.00"},"renewalDate":"2027-06-01","termEndDate":"2046-06-01","documentRefIds":["doc-policy-2026"]}}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"account":{"id":"vanguard-taxable","name":"Vanguard Taxable","owners":["alex"],"institution":"Vanguard","kind":"brokerage","asOf":"2026-06-01","balance":{"status":"known","value":{"currency":"USD","amount":"142387.43"}},"holdings":[{"name":"Vanguard Total Stock Market ETF","symbol":"VTI","value":{"currency":"USD","amount":"142387.43"},"assetClass":"us_equity"}]}}
JSON
./planfi --db "$db" --json ops save-data-source <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"vanguard-stmt","name":"Vanguard Custodian Statement","kind":"statement_file","providerLabel":"vanguard-custodian","supportedDomains":["balances"],"valuationPolicy":"observed","defaultMaxStaleDays":7,"bindings":[{"targetRef":"account:vanguard-taxable","externalAccountId":"vg-1","supportedDomains":["balances"],"domainAuthority":{"balances":10}}]}}
JSON
./planfi --db "$db" --json ops save-data-source <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"agg-feed","name":"Synthetic Aggregator Feed","kind":"aggregator","providerLabel":"synthetic-agg","supportedDomains":["balances"],"valuationPolicy":"observed","defaultMaxStaleDays":7,"bindings":[{"targetRef":"account:vanguard-taxable","externalAccountId":"agg-1","supportedDomains":["balances"],"domainAuthority":{"balances":20}}]}}
JSON
./planfi --db "$db" --json ops save-lender-loan <<'JSON'
{"id":"mortgage-1","date":"2026-05-31","principal":{"currency":"USD","amount":"312450.18"},"openingEscrow":{"currency":"USD","amount":"0.00"}}
JSON

# 2. Submit an LLM extraction with modelConfidenceBps=10000 and a staged C6 ChangeProposal.
#    Evidence persists strictly as unverified_extraction, canonical policy stays $1,000,000.00,
#    and discover-missing-evidence flags both extracted policy fields for human review.
./planfi --db "$db" --json ops intake-document-extraction <<'JSON'
{
  "id": "intake-policy-llm-1",
  "effectiveAt": "2026-06-30",
  "documentRefId": "doc-policy-2026",
  "documentProfile": "insurance_policy",
  "extractionMethod": "llm_extraction",
  "extractionAgent": "external-llm-v2",
  "completeness": "complete",
  "observedAt": "2026-06-30T14:00:00Z",
  "facts": [
    {"targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1500000.00"}},"effectiveDate":"2026-06-30","locator":{"pageStart":1,"section":"Declarations"},"modelConfidenceBps":10000},
    {"targetRef":"policy:term-20y","fieldPath":"/annualPremium","value":{"kind":"usd","usd":{"currency":"USD","amount":"1425.75"}},"effectiveDate":"2026-06-30","locator":{"pageStart":1,"section":"Declarations"},"modelConfidenceBps":10000}
  ],
  "proposedChanges": {
    "id": "prop-policy-extract-1",
    "title": "Update term-20y coverage from declarations extraction",
    "proposedBy": "external-llm-v2",
    "effectiveAt": "2026-06-30",
    "operations": [
      {
        "op": "save-insurance-policy",
        "targetRef": {"domain":"insurance-policy","keyParts":["term-20y"]},
        "expectedRevision": "1",
        "effectiveAt": "2026-06-30",
        "payload": {"id":"term-20y","kind":"term_life","carrier":"Harbor Mutual Life","policyNumber":"TL-2026-1001","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1500000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1200.00"},"renewalDate":"2027-06-01","termEndDate":"2046-06-01","documentRefIds":["doc-policy-2026"]}
      }
    ]
  }
}
JSON
./planfi --db "$db" --json ops get-insurance-policy <<'JSON'
{"id":"term-20y"}
JSON
./planfi --db "$db" --json ops discover-missing-evidence <<'JSON'
{"asOf":"2026-06-30","scopes":["insurance_risk"]}
JSON

# 3. Record a 1-cent A1 conflict ($142,387.43 rank 10 vs $142,387.42 rank 20), assess it
#    (authority_resolvable, recommendedWinnerEvidenceId: ev-vanguard), resolve via authority_precedence,
#    and replay bi-temporally at 2026-06-30 (pre-resolution conflict) vs 2026-07-15 (clean winner).
./planfi --db "$db" --json ops save-evidence-ref <<'JSON'
{"effectiveAt":"2026-06-30","payload":{"id":"ev-vanguard","targetRef":"account:vanguard-taxable","fieldPath":"/balance","value":{"kind":"usd","usd":{"currency":"USD","amount":"142387.43"}},"dataSourceId":"vanguard-stmt","dataSourceDomain":"balances","effectiveDate":"2026-06-30","observedAt":"2026-06-30T12:00:00Z","extractionMethod":"authoritative_feed","qualityState":"authoritative_observed","verificationStatus":"verified"}}
JSON
./planfi --db "$db" --json ops save-evidence-ref <<'JSON'
{"effectiveAt":"2026-06-30","payload":{"id":"ev-agg","targetRef":"account:vanguard-taxable","fieldPath":"/balance","value":{"kind":"usd","usd":{"currency":"USD","amount":"142387.42"}},"dataSourceId":"agg-feed","dataSourceDomain":"balances","effectiveDate":"2026-06-30","observedAt":"2026-06-30T12:05:00Z","extractionMethod":"authoritative_feed","qualityState":"authoritative_observed","verificationStatus":"verified"}}
JSON
./planfi --db "$db" --json ops assess-evidence-conflicts <<'JSON'
{"asOf":"2026-06-30","targetRefs":["account:vanguard-taxable"],"fieldPaths":["/balance"]}
JSON
./planfi --db "$db" --json ops resolve-evidence-conflict <<'JSON'
{"targetRef":"account:vanguard-taxable","fieldPath":"/balance","effectiveDate":"2026-06-30","winningEvidenceId":"ev-vanguard","resolutionPolicy":"authority_precedence","resolvedAt":"2026-07-05T15:00:00Z","effectiveAt":"2026-07-05","loserAction":"superseded","reason":"Custodian statement rank 10 supersedes aggregator rank 20.","expectedRevisions":{"ev-vanguard":"1","ev-agg":"1"}}
JSON
./planfi --db "$db" --json ops assess-evidence-conflicts <<'JSON'
{"asOf":"2026-06-30","targetRefs":["account:vanguard-taxable"],"fieldPaths":["/balance"]}
JSON
./planfi --db "$db" --json ops assess-evidence-conflicts <<'JSON'
{"asOf":"2026-07-15","targetRefs":["account:vanguard-taxable"],"fieldPaths":["/balance"]}
JSON

# 4. Seed verified May loan evidence ($312,450.18 / 612 bps), submit an incorrect OCR loan intake
#    ($31,245.02 / 6125 bps), verify canonical loan:mortgage-1 is untouched, and reject OCR evidence.
./planfi --db "$db" --json ops save-evidence-ref <<'JSON'
{"effectiveAt":"2026-05-31","payload":{"id":"ev-loan-may-bal","targetRef":"loan:mortgage-1","fieldPath":"/remainingBalance","value":{"kind":"usd","usd":{"currency":"USD","amount":"312450.18"}},"documentRefId":"doc-loan-may","locator":{"pageStart":1,"section":"Balance"},"effectiveDate":"2026-05-31","observedAt":"2026-05-31T12:00:00Z","extractionMethod":"manual_entry","qualityState":"authoritative_observed","verificationStatus":"verified","verifiedByEntityId":"alex","verifiedAt":"2026-05-31T12:05:00Z"}}
JSON
./planfi --db "$db" --json ops save-evidence-ref <<'JSON'
{"effectiveAt":"2026-06-30","payload":{"id":"ev-loan-june-bad-ocr","targetRef":"loan:mortgage-1","fieldPath":"/remainingBalance","value":{"kind":"usd","usd":{"currency":"USD","amount":"31245.02"}},"documentRefId":"doc-loan-june","locator":{"pageStart":1,"section":"Balance"},"effectiveDate":"2026-06-30","observedAt":"2026-06-30T15:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified","modelConfidenceBps":9900}}
JSON
./planfi --db "$db" --json ops assess-evidence-conflicts <<'JSON'
{"asOf":"2026-06-30","targetRefs":["loan:mortgage-1"],"fieldPaths":["/remainingBalance"]}
JSON
./planfi --db "$db" --json ops verify-evidence-ref <<'JSON'
{"id":"ev-loan-june-bad-ocr","action":"reject","verifiedByEntityId":"alex","verifiedAt":"2026-06-30T16:00:00Z","effectiveAt":"2026-06-30","verificationNote":"OCR dropped trailing digit.","expectedRevision":"1"}
JSON
./planfi --db "$db" --json ops assess-evidence-conflicts <<'JSON'
{"asOf":"2026-06-30","targetRefs":["loan:mortgage-1"],"fieldPaths":["/remainingBalance"]}
JSON

# 5. Exercise partial trust extraction, exact replay duplicate (status: duplicate), rev 2 incremental
#    update, and DocumentRef.SHA256 drift (source_document_changed).
./planfi --db "$db" --json ops intake-document-extraction <<'JSON'
{"id":"intake-trust-1","effectiveAt":"2026-06-30","documentRefId":"doc-trust-1","documentProfile":"trust","extractionMethod":"llm_extraction","extractionAgent":"trust-extractor-v1","completeness":"partial","observedAt":"2026-06-30T15:00:00Z","facts":[{"targetRef":"instrument:trust-1","fieldPath":"/effectiveDate","value":{"kind":"date","date":"2024-03-15"},"effectiveDate":"2024-03-15","locator":{"pageStart":1,"section":"Preamble"}}],"unextractedFields":["/trusteeEntityIds/0"]}
JSON
./planfi --db "$db" --json ops intake-document-extraction <<'JSON'
{"id":"intake-trust-1","effectiveAt":"2026-06-30","documentRefId":"doc-trust-1","documentProfile":"trust","extractionMethod":"llm_extraction","extractionAgent":"trust-extractor-v1","completeness":"partial","observedAt":"2026-06-30T15:00:00Z","facts":[{"targetRef":"instrument:trust-1","fieldPath":"/effectiveDate","value":{"kind":"date","date":"2024-03-15"},"effectiveDate":"2024-03-15","locator":{"pageStart":1,"section":"Preamble"}}],"unextractedFields":["/trusteeEntityIds/0"]}
JSON
./planfi --db "$db" --json ops intake-document-extraction <<'JSON'
{"id":"intake-trust-1","expectedRevision":"1","effectiveAt":"2026-06-30","documentRefId":"doc-trust-1","documentProfile":"trust","extractionMethod":"llm_extraction","extractionAgent":"trust-extractor-v1","completeness":"complete","observedAt":"2026-06-30T16:00:00Z","facts":[{"targetRef":"instrument:trust-1","fieldPath":"/effectiveDate","value":{"kind":"date","date":"2024-03-15"},"effectiveDate":"2024-03-15","locator":{"pageStart":1,"section":"Preamble"}},{"targetRef":"instrument:trust-1","fieldPath":"/trusteeEntityIds/0","value":{"kind":"string","string":"alex"},"effectiveDate":"2024-03-15","locator":{"pageStart":3,"section":"Article II"}}]}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{"expectedRevision":"1","effectiveAt":"2026-07-01","payload":{"id":"doc-trust-1","kind":"trust","title":"Rivera Revocable Trust (Amended)","uri":"file:///demo/private/Trust-2024.pdf","sha256":"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee","effectiveDate":"2026-07-01","verifiedAt":"2026-07-01T12:00:00Z","linkedRefs":["entity:rivera-trust"]}}
JSON
./planfi --db "$db" --json ops discover-missing-evidence <<'JSON'
{"asOf":"2026-07-01","scopes":["estate_ownership"],"targetRefs":["instrument:trust-1"]}
JSON

# 6. Verify default read-only planfi mcp permits the 6 evidence read ops while blocking
#    all 5 evidence write ops with write_not_permitted and preserving exactly 7 curated tools.
./planfi --db "$db" mcp <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"evidence","includeWriteOps":true}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"discover-missing-evidence","request":{"asOf":"2026-07-01"}}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"assess-evidence-conflicts","request":{"asOf":"2026-07-01"}}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-evidence-ref","request":{"effectiveAt":"2026-07-01","payload":{"id":"ev-blocked"}}}}}
JSONL
```

## Key expected results

| Step | Operation | Expected outcome |
| --- | --- | --- |
| LLM extraction (`modelConfidenceBps: 10000`) | `intake-document-extraction` / `get-insurance-policy` / `discover-missing-evidence` | Persists 2 `unverified_extraction` (`verificationStatus: "unverified"`) `EvidenceRef`s and stages pending C6 `ChangeProposal` `prop-policy-extract-1` with RFC 6901 `/coverageAmount/amount` diff (`"1000000.00"` -> `"1500000.00"`); canonical `policy:term-20y` stays untouched at `$1,000,000.00`; `discover-missing-evidence` flags both fields with `requiresVerification: true`, `requiresHumanApproval: true`. |
| 1-cent A1 authority conflict & bi-temporal replay | `assess-evidence-conflicts` / `resolve-evidence-conflict` | `$142,387.43` (rank 10) vs. `$142,387.42` (rank 20) reports `effectiveState: "conflicting"`, `conflictStatus: "authority_resolvable"`, `disagreementDeltaUsd: "$0.01"`, `recommendedWinnerEvidenceId: "ev-vanguard"`, `requiresHumanApproval: false`; `resolve-evidence-conflict` supersedes `ev-agg`; replaying at `asOf: "2026-06-30"` reproduces the conflict while `asOf: "2026-07-15"` returns clean `authoritative_observed` `ev-vanguard`. |
| Incorrect OCR loan misread & rejection | `assess-evidence-conflicts` / `verify-evidence-ref` | `$31,245.02` vs. verified `$312,450.18` surfaces `unverified_pending_supersession` (`disagreementDeltaUsd: "$281,205.16"`, `incumbentVerifiedEvidenceId: "ev-loan-may-bal"`, `requiresHumanApproval: true`); rejecting via `verify-evidence-ref` (`action: "reject"`) clears conflicts while preserving immutable history. |
| Partial intake, duplicate replay, rev 2 update & SHA-256 drift | `intake-document-extraction` / `discover-missing-evidence` | Exact replay returns `status: "duplicate"`, `createdEvidenceCount: 0`, `duplicateFactCount: 1`; incremental update with `expectedRevision: "1"` advances to `revision: "2"` and adds 1 `EvidenceRef`; mutating `doc-trust-1` SHA-256 emits `code: "source_document_changed"` without ever leaking local `file:///` URIs or advisor contact PII. |
| Default read-only MCP enforcement | `planfi mcp` | `evidence` catalog lists 11 ops (6 read `permitted: true`, 5 write `permitted: false`); `discover-missing-evidence` and `assess-evidence-conflicts` execute read-only; `save-evidence-ref` returns `isError: true` with `code: "write_not_permitted"`. |

See [evidence operations reference](../operations.md#evidence), [household financial data sources](../data-sources.md#household-financial-data-sources-and-normalized-ingestion), [C11 field-level evidence storage schema v25](../storage.md#c11-field-level-evidence-and-document-extraction-intake-schema-v25), and [MCP integration](../integration.md#connect-an-ai-assistant-over-mcp-planfi-mcp).
