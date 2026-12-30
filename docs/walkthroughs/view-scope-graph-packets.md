# Export role-scoped household graphs and offline spouse/advisor packets

This walkthrough creates a temporary synthetic SQLite household offline and exercises the complete C8 + `VisibilityPolicy/v1` workflow: projecting least-privilege `HouseholdGraph/v1` snapshots across `ViewScope` presets and composable `VisibilityPolicy/v1` rules (`ops household-graph`), generating all five self-contained CSP-hardened offline packets (`spouse`, `continuity`, `ownership`, `cpa`, `estate`) via both `ops export-packet` and the top-level `planfi packet` CLI (including `--visibility-policy FILE`, atomic `0600` `--out` writes, and standalone `--format svg` diagrams), querying `ops audit-log` under restricted presets and custom policies, and enforcing both default read-only mode and host-pinned `--visibility-policy` / `--max-view-scope` ceilings in `planfi mcp`.

```sh
set -eu
work="$(mktemp -d)"
db="$work/packets-demo.sqlite"

# 1. Seed a synthetic household spanning entities, estate instruments (trust + medical POA),
#    brokerage realized lot + dividend, HSA receipt, primary residence + utility autopay,
#    insurance policy, ownership edge, documents (with local file:///demo/ URIs), and advisors.
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"ren","kind":"person","displayName":"Ren Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"rivera-trust","kind":"trust","displayName":"Rivera Living Trust"}}
JSON
./planfi --db "$db" --json ops save-estate-instrument <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "id": "trust-1",
    "kind": "revocable_trust",
    "subjectRefs": ["entity:rivera-trust"],
    "appointments": [
      {"role": "grantor", "priority": 1, "entityRef": "entity:alex"},
      {"role": "trustee", "priority": 1, "entityRef": "entity:alex"},
      {"role": "successor_trustee", "priority": 2, "entityRef": "entity:ren"}
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-estate-instrument <<'JSON'
{
  "effectiveAt": "2026-01-01",
  "payload": {
    "id": "med-poa-alex",
    "kind": "med_poa",
    "subjectRefs": ["entity:alex"],
    "appointments": [{"role": "agent", "priority": 1, "entityRef": "entity:ren"}]
  }
}
JSON

./planfi --db "$db" --json ops set-opening-cash <<'JSON'
{"date":"2026-05-01","amount":{"currency":"USD","amount":"12500.00"}}
JSON
./planfi --db "$db" --json ops save-manual-posting <<'JSON'
{"id":"checking-pharmacy-1","destination":"checking-1","date":"2026-05-15","payee":"Corner Pharmacy","amount":{"currency":"USD","amount":"-48.50"},"category":"pharmacy"}
JSON

# Brokerage with realized long-term sale and qualified dividend.
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "account": {
    "id": "acct-taxable",
    "name": "Joint Taxable Brokerage",
    "owners": ["alex", "ren"],
    "institution": "Example Brokerage",
    "kind": "brokerage",
    "asOf": "2026-01-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "100000.00"}},
    "holdings": [
      {"name": "Settlement Cash", "assetClass": "cash", "value": {"currency": "USD", "amount": "75000.00"}},
      {"name": "VTI", "symbol": "VTI", "assetClass": "us_equity", "value": {"currency": "USD", "amount": "25000.00"}, "costBasis": {"currency": "USD", "amount": "25000.00"}, "lot": {"id": "lot-vti", "acquired": "2025-01-10", "acquisitionType": "purchase", "shares": 100}}
    ]
  }
}
JSON
./planfi --db "$db" --json ops post-brokerage-dividend <<'JSON'
{"account":"acct-taxable","revision":"1","dividend":{"id":"div-2026-q1","date":"2026-03-20","symbol":"VTI","amount":{"currency":"USD","amount":"412.55"},"taxCharacter":"qualified"}}
JSON
./planfi --db "$db" --json ops post-brokerage-trade <<'JSON'
{"account":"acct-taxable","revision":"2","trade":{"id":"sell-vti-1","date":"2026-06-15","side":"sell","symbol":"VTI","lotId":"lot-vti","shares":100,"price":{"currency":"USD","amount":"280.00"},"commission":{"currency":"USD","amount":"10.00"}}}
JSON

# HSA account and unreimbursed QME shoebox receipt.
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{"account":{"id":"acct-hsa","name":"Family HSA","owners":["alex"],"institution":"Example HSA","kind":"hsa","openedOn":"2020-01-01","asOf":"2026-06-15","balance":{"status":"known","value":{"currency":"USD","amount":"18500.00"}}}}
JSON
./planfi --db "$db" --json ops save-hsa-receipt <<'JSON'
{"receipt":{"id":"hsa-2026-1","hsaAccountId":"acct-hsa","serviceDate":"2026-04-10","provider":"Pacific Vision","description":"Optical exam","amount":{"currency":"USD","amount":"850.25"}}}
JSON

# Primary residence, mortgage, recurring utility autopay, vehicle ($0.00 known), policy, and ownership edge.
./planfi --db "$db" --json ops save-lender-loan <<'JSON'
{"id":"home-mortgage","date":"2020-05-01","principal":{"currency":"USD","amount":"200000.00"},"defaultApr":0.06,"originalTermMonths":360,"monthlyPI":{"currency":"USD","amount":"1199.10"}}
JSON
./planfi --db "$db" --json ops save-real-estate-property <<'JSON'
{"property":{"id":"home","name":"Elm Street Home","kind":"primary_residence","owner":"Alex & Ren","purchaseDate":"2020-05-01","purchasePrice":{"currency":"USD","amount":"400000.00"},"primaryResidenceStartDate":"2020-05-01","primaryResidenceEndDate":"2030-05-01","lenderLoanId":"home-mortgage"}}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{"entry":{"id":"home-water","kind":"expense","name":"City Water","amount":{"currency":"USD","amount":"95.00"},"frequency":"monthly","startDate":"2026-01-10","obligationMeta":{"linkedPropertyId":"home","provider":"City Water Utility","accountNumberLast4":"7391","autopay":true,"paymentMethodRef":"account:checking-1","portalUrl":"https://water.example/pay","notes":"Auto-drafted on the 10th"}}}
JSON
./planfi --db "$db" --json ops save-other-asset <<'JSON'
{"effectiveAt":"2026-06-15","payload":{"id":"car-1","kind":"vehicle","name":"Family Sedan","valuationUsd":{"currency":"USD","amount":"0.00"},"valuedAsOf":"2026-06-15","custodyNote":"Title stored in home fireproof safe"}}
JSON
./planfi --db "$db" --json ops save-insurance-policy <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"id":"life-alex","kind":"term_life","carrier":"Synthetic Life","policyNumber":"POL-44210","employerSponsored":true,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"900.00"},"renewalDate":"2026-12-01","termEndDate":"2036-12-01","beneficiaries":{"primary":[{"entityId":"ren","bps":10000}]}}}
JSON
./planfi --db "$db" --json ops save-ownership-edge <<'JSON'
{"effectiveAt":"2026-01-01","payload":{"assetRef":"property:home","currentTitling":{"kind":"joint","holderRefs":["entity:alex","entity:ren"]},"targetTitling":{"kind":"trust","holderRefs":["entity:rivera-trust"]},"fundingStatus":"pending","owners":[{"entityRef":"entity:alex","bps":5000},{"entityRef":"entity:ren","bps":5000}],"beneficiaries":{"applicability":"not_applicable"},"transferEvidence":"none"}}
JSON

# Document references (with local file:///demo/ URIs) and advisor contacts.
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{"effectiveAt":"2026-01-15","payload":{"id":"doc-deed","kind":"deed","title":"Elm Street Deed","uri":"file:///demo/vault/elm-deed.pdf","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","effectiveDate":"2020-05-01","verifiedAt":"2026-05-01T12:00:00Z","linkedRefs":["property:home"]}}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{"effectiveAt":"2026-01-15","payload":{"id":"doc-1040","kind":"1040","title":"2025 Form 1040","uri":"file:///demo/vault/2025-1040.pdf","sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","effectiveDate":"2026-04-15","taxYear":2025,"linkedRefs":["entity:alex"]}}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{"effectiveAt":"2026-01-15","payload":{"id":"doc-med-poa","kind":"poa","poaType":"medical","title":"Alex Medical POA","uri":"file:///demo/vault/med-poa.pdf","sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","effectiveDate":"2026-01-15","linkedRefs":["entity:alex"]}}
JSON
./planfi --db "$db" --json ops save-advisor-contact <<'JSON'
{"effectiveAt":"2026-01-15","payload":{"id":"cpa-1","role":"cpa","name":"Jordan Lee CPA","firm":"Rivera Tax Advisory","email":"cpa@example.test","phone":"555-0101","notes":"Prefers PDF organizer by March 1","linkedRefs":["entity:alex"]}}
JSON
./planfi --db "$db" --json ops save-advisor-contact <<'JSON'
{"effectiveAt":"2026-01-15","payload":{"id":"attorney-1","role":"estate_attorney","name":"Morgan Patel Esq","firm":"Patel Estate Law","email":"estate@example.test","phone":"555-0102","notes":"Drafted 2026 trust restatement","linkedRefs":["entity:rivera-trust"]}}
JSON
```

Now project the same household snapshot through `ops household-graph` under multiple `ViewScope` roles (`full`, `cpa`, `estate_attorney`, `insurance_broker`) and inspect scoped `ops audit-log` output (medical POA revisions stay invisible to `cpa`, and unknown `viewScope` values fail closed at `/viewScope`):

```sh
# 2. Project HouseholdGraph/v1 across ViewScope roles (read-only snapshot, post-redaction GraphDigest).
./planfi --db "$db" --json ops household-graph <<'JSON'
{"asOf":"2026-06-15","viewScope":"full"}
JSON
./planfi --db "$db" --json ops household-graph <<'JSON'
{"asOf":"2026-06-15","viewScope":"cpa"}
JSON
./planfi --db "$db" --json ops household-graph <<'JSON'
{"asOf":"2026-06-15","viewScope":"estate_attorney"}
JSON
./planfi --db "$db" --json ops household-graph <<'JSON'
{"asOf":"2026-06-15","viewScope":"insurance_broker"}
JSON

# Scoped audit-log omits medical POA and insurance revisions under viewScope=cpa.
./planfi --db "$db" --json ops audit-log <<'JSON'
{"viewScope":"cpa","limit":50}
JSON

# Invalid ViewScope fails closed with invalid_input at /viewScope.
./planfi --db "$db" --json ops household-graph <<'JSON' || true
{"asOf":"2026-06-15","viewScope":"admin"}
JSON
```

Next, generate all five offline packets via both `ops export-packet` and the top-level `planfi packet` CLI (`spouse`, `continuity`, `ownership`, `cpa`, `estate`), writing atomic `0600` files for HTML and standalone SVG exports while verifying overwrite protection without `--force`:

```sh
# 3. Export packets via typed ops export-packet (JSON + SVG) and top-level planfi packet CLI (HTML + SVG).
./planfi --db "$db" --json ops export-packet <<'JSON'
{"kind":"spouse","asOf":"2026-06-15","format":"json"}
JSON
./planfi --db "$db" --json ops export-packet <<'JSON'
{"kind":"spouse","asOf":"2026-06-15","format":"json","realEstateMarketValues":{"home":{"currency":"USD","amount":"450000.00"}}}
JSON
./planfi --db "$db" --json ops export-packet <<'JSON'
{"kind":"cpa","asOf":"2026-06-15","taxYear":2026,"format":"json"}
JSON

./planfi --db "$db" packet spouse --as-of 2026-06-15 --out "$work/spouse.html"
./planfi --db "$db" packet continuity --as-of 2026-06-15 --out "$work/continuity.html"
./planfi --db "$db" packet ownership --as-of 2026-06-15 --out "$work/ownership.html"
./planfi --db "$db" packet ownership --as-of 2026-06-15 --format svg --out "$work/ownership.svg"
./planfi --db "$db" packet cpa --as-of 2026-06-15 --tax-year 2026 --out "$work/cpa.html"
./planfi --db "$db" packet estate --as-of 2026-06-15 --out "$work/estate.html"
./planfi --db "$db" packet estate --as-of 2026-06-15 --format svg --out "$work/estate.svg"

# Overwriting an existing --out file fails closed unless --force is supplied.
./planfi --db "$db" packet spouse --as-of 2026-06-15 --out "$work/spouse.html" || true
./planfi --db "$db" packet spouse --as-of 2026-06-15 --out "$work/spouse.html" --force
```

Next, compose a stateless `VisibilityPolicy/v1` document (per-account/per-entity `allowAssetRefs`, explicit `denyDomains`, `taxYears`, and `effectiveRange`) and exercise it across `ops household-graph`, `ops audit-log`, `ops export-packet`, and `planfi packet --visibility-policy`. Custom projections emit output-only `scopeMeta.viewScope: "custom"`, a canonical 64-hex `scopeMeta.policyDigest`, and static database-independent `policyOmittedDomains` tokens (`"asset-ref-subset"`, `"tax-year-window"`, `"effective-date-window"`) without ever echoing raw `denyAssetRefs` IDs:

```sh
# 4. Compose a custom VisibilityPolicy/v1 file (max 64 KiB; additionalProperties: false)
#    restricting a tax reviewer to Alex + taxable brokerage + home for 2026 with HSA omitted.
cat > "$work/cpa-2026-policy.json" <<'JSON'
{
  "schemaVersion": 1,
  "baseScope": "cpa",
  "allowAssetRefs": ["entity:alex", "account:acct-taxable", "property:home"],
  "denyAssetRefs": ["account:acct-hsa"],
  "denyDomains": ["hsa-receipt"],
  "taxYears": [2026],
  "effectiveRange": {"from": "2026-01-01", "until": "2026-12-31"}
}
JSON

# Project HouseholdGraph/v1, AuditLog/v1, and ExportPacket/v1 with custom VisibilityPolicy/v1.
./planfi --db "$db" --json ops household-graph <<'JSON'
{
  "asOf": "2026-06-15",
  "visibilityPolicy": {
    "schemaVersion": 1,
    "baseScope": "cpa",
    "allowAssetRefs": ["entity:alex", "account:acct-taxable", "property:home"],
    "denyAssetRefs": ["account:acct-hsa"],
    "denyDomains": ["hsa-receipt"],
    "taxYears": [2026],
    "effectiveRange": {"from": "2026-01-01", "until": "2026-12-31"}
  }
}
JSON
./planfi --db "$db" --json ops audit-log <<'JSON'
{
  "limit": 50,
  "visibilityPolicy": {
    "schemaVersion": 1,
    "baseScope": "cpa",
    "allowAssetRefs": ["entity:alex", "account:acct-taxable", "property:home"],
    "denyDomains": ["hsa-receipt"],
    "taxYears": [2026],
    "effectiveRange": {"from": "2026-01-01", "until": "2026-12-31"}
  }
}
JSON
./planfi --db "$db" --json ops export-packet <<'JSON'
{
  "kind": "cpa",
  "asOf": "2026-06-15",
  "taxYear": 2026,
  "format": "json",
  "visibilityPolicy": {
    "schemaVersion": 1,
    "baseScope": "cpa",
    "allowAssetRefs": ["entity:alex", "account:acct-taxable", "property:home"],
    "denyDomains": ["hsa-receipt"],
    "taxYears": [2026],
    "effectiveRange": {"from": "2026-01-01", "until": "2026-12-31"}
  }
}
JSON

# Export a scoped HTML packet with --visibility-policy FILE.
./planfi --db "$db" packet cpa --as-of 2026-06-15 --tax-year 2026 \
  --visibility-policy "$work/cpa-2026-policy.json" --out "$work/cpa-scoped.html"

# Supplying both viewScope and visibilityPolicy (or --scope and --visibility-policy)
# fails closed with invalid_input at /visibilityPolicy.
./planfi --db "$db" --json ops household-graph <<'JSON' || true
{"asOf":"2026-06-15","viewScope":"cpa","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa"}}
JSON
./planfi --db "$db" packet cpa --as-of 2026-06-15 --scope cpa \
  --visibility-policy "$work/cpa-2026-policy.json" --out "$work/cpa-conflict.html" || true
```

Finally, verify `planfi mcp` in both default read-only mode and under host-pinned visibility ceilings (`--visibility-policy FILE` and `--max-view-scope SCOPE`): default mode permits `packets` ops and scoped `audit-log` while blocking canonical writes (`write_not_permitted`) even with `"viewScope": "full"`, while a non-`full` host ceiling automatically narrows omitted scopes (never defaulting to `full`), rejects caller widening before opening SQLite (`scope_widening_denied`), hard-blocks unscoped household reads (`policy_enforced_op_required`), hard-blocks all writes including `stage-change-proposal` (`write_not_permitted`), and fails startup when combined with `--allow-writes`:

```sh
# 5. Default read-only MCP permits household-graph, export-packet, and scoped audit-log,
#    and proves ViewScope is redaction only (never write authorization).
./planfi --db "$db" mcp <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"packets"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","viewScope":"cpa"}}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"ownership","asOf":"2026-06-15","format":"svg"}}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"viewScope":"cpa","limit":50}}}}
{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-entity","request":{"viewScope":"full","effectiveAt":"2026-06-15","payload":{"id":"blocked","kind":"person","displayName":"Blocked"}}}}}
JSONL

# 6. Host-pinned MCP visibility ceiling (--visibility-policy FILE):
#    - planfi_ops_catalog emits visibilityCeilingActive: true
#    - omitted scope on household-graph inherits the pinned ceiling (never full)
#    - widening to viewScope: "full" fails closed (scope_widening_denied)
#    - unscoped reads (planfi_household_review, list-investment-accounts) fail closed (policy_enforced_op_required)
#    - stage-change-proposal and writes fail closed (write_not_permitted)
./planfi --db "$db" mcp --visibility-policy "$work/cpa-2026-policy.json" <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"includeWriteOps":true}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15"}}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","viewScope":"full"}}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15"}}}
{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-investment-accounts","request":{}}}}
{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"stage-change-proposal","request":{"id":"prop-1","title":"Blocked","proposedBy":"agent","effectiveAt":"2026-06-15","operations":[]}}}}
JSONL

# Preset host ceiling (--max-view-scope) works identically; combining a non-full ceiling
# with --allow-writes fails closed at startup before serving any JSON-RPC frame.
./planfi --db "$db" mcp --max-view-scope cpa <<'JSONL'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15"}}}}
JSONL
./planfi --db "$db" mcp --visibility-policy "$work/cpa-2026-policy.json" --allow-writes </dev/null || true
```

The `ops export-packet` CPA response for this synthetic household reports exact-cent realized lot totals (`$27,990.00` net proceeds after the `$10.00` commission, `$25,000.00` allocated basis, `+$2,990.00` long-term gain, annotated `"before wash-sale adjustments"`), `$412.55` qualified dividends, `$850.25` unreimbursed HSA QME carryforward, and the mandatory `authorizationBoundaryNotice`:

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "schemaVersion": 1,
    "kind": "cpa",
    "format": "json",
    "asOf": "2026-06-15",
    "scopeMeta": {
      "viewScope": "cpa",
      "authorizationBoundaryNotice": "ViewScope is a deterministic read-only output redaction projection, not caller authentication, household isolation, or write authorization."
    },
    "cpa": {
      "taxYear": 2026,
      "realizedLots": {
        "annotation": "before wash-sale adjustments",
        "totalNetProceeds": {"currency": "USD", "amount": "27990.00"},
        "totalAllocatedBasis": {"currency": "USD", "amount": "25000.00"},
        "longTermNetGain": {"currency": "USD", "amount": "2990.00"},
        "totalNetRealizedGain": {"currency": "USD", "amount": "2990.00"}
      },
      "dividendsAndInterest": {
        "qualifiedDividends": {"currency": "USD", "amount": "412.55"},
        "totalDividends": {"currency": "USD", "amount": "412.55"}
      },
      "hsaShoebox": {
        "taxYearIncurred": {"currency": "USD", "amount": "850.25"},
        "cumulativeUnreimbursedAsOf": {"currency": "USD", "amount": "850.25"}
      }
    }
  }
}
```

**Redaction vs. authorization boundary, host ceilings, and explicit v1 non-goals:** Both `ViewScope` presets (`full`, `spouse`, `cpa`, `estate_attorney`, `insurance_broker`, `executor`) and composable `VisibilityPolicy/v1` rules are deterministic, fail-closed, read-only **output redaction projections**—never caller authentication, actor identity, household database isolation, or write authorization. Embedding applications authenticate callers, select the authorized household database, and bind or pin the caller's effective policy (using `planfi mcp --visibility-policy FILE` or `--max-view-scope SCOPE` for untrusted MCP callers). Write authorization remains strictly orthogonal and governed separately by default read-only SQLite `mode=ro` vs. `--allow-writes`, C6 `ProposalStagingStore`, A3 `StandingAuthorization`, and A5 external execution gating. Explicit v1 non-goals: PlanFi enforces visible-only rollups and zero-existence-oracle `ScopeProjectionMeta/v1` within a single policy, not differential privacy, k-anonymity, or immunity against cross-query difference attacks if a host grants conflicting overlapping policies to the same untrusted principal; `VisibilityPolicy/v1` is stateless with zero SQLite/PostgreSQL migrations (no persisted household-named policy profiles in v1); and `allowAssetRefs` performs no implicit multi-hop `OwnershipEdge` traversal in v1. All five HTML/SVG packets render 100% offline with strict `script-src 'none'` Content Security Policy and zero external URLs.
