# Track alternative assets, per-house utilities, and property-summary continuity

This walkthrough creates a temporary synthetic SQLite household offline, records alternative assets (`OtherAsset`) with exact-cent valuations, observable `$0.00`, and unvalued `missing-valuation` completeness in `ops household-currency-report`, confirms that a 12-word BIP-39 seed phrase fails closed without mutating storage, links per-house utilities, credit card holders/autopay, mortgages, §121 `capital_improvement` receipts, deeds, and C1 titling to two properties, and audits both houses with `ops property-summary` across the 23-month -> 24-month PMI drop boundary.

```sh
set -eu
db="$(mktemp -d)/other-assets-property-plumbing.sqlite"

# 1. Seed opening cash ($10,000.00) and record alternative assets:
#    - llc-1: $25,000.07 private business (costBasisUsd $10,000.00 excluded from net worth)
#    - boat-1: explicit observable $0.00 valuation
#    - crypto-1: benign self-custody operational note (no valuation yet, added after known total)
./planfi --db "$db" --json ops set-opening-cash <<'JSON'
{"date":"2026-01-01","amount":{"currency":"USD","amount":"10000.00"}}
JSON
./planfi --db "$db" --json ops save-other-asset <<'JSON'
{
  "effectiveAt": "2026-03-01",
  "payload": {
    "id": "llc-1",
    "kind": "private_business",
    "name": "Family Holdings LLC",
    "valuationUsd": {"currency": "USD", "amount": "25000.07"},
    "valuedAsOf": "2026-03-01",
    "costBasisUsd": {"currency": "USD", "amount": "10000.00"}
  }
}
JSON
./planfi --db "$db" --json ops save-other-asset <<'JSON'
{
  "effectiveAt": "2026-04-01",
  "payload": {
    "id": "boat-1",
    "kind": "boat",
    "name": "Lake Skiff",
    "valuationUsd": {"currency": "USD", "amount": "0.00"},
    "valuedAsOf": "2026-04-01"
  }
}
JSON

# Net worth as of 2026-06-30: $10,000.00 + $25,000.07 + $0.00 = $35,000.07 known.
./planfi --db "$db" --json ops household-currency-report <<'JSON'
{"asOf":"2026-06-30"}
JSON

# 2. Record an unvalued promissory note (valuationUsd and valuedAsOf omitted):
#    knownNetWorth stays $35,000.07 while netWorth becomes unknown (incomplete-inputs).
./planfi --db "$db" --json ops save-other-asset <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "note-1",
    "kind": "note",
    "name": "Family Promissory Note"
  }
}
JSON
./planfi --db "$db" --json ops household-currency-report <<'JSON'
{"asOf":"2026-06-30"}
JSON

# 3. Record benign crypto custody metadata; verify a 12-word BIP-39 phrase fails closed.
./planfi --db "$db" --json ops save-other-asset <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "id": "crypto-1",
    "kind": "crypto_custody",
    "name": "Cold Storage Hardware",
    "custodyNote": "2-of-3 hardware signers; steel backup instructions in family binder."
  }
}
JSON
if ./planfi --db "$db" --json ops save-other-asset <<'JSON'
{
  "effectiveAt": "2026-06-02",
  "payload": {
    "id": "bad-bip39",
    "kind": "crypto_custody",
    "name": "Rejected Seed Phrase",
    "custodyNote": "abandon ability able about above absent absorb abstract absurd abuse access accident"
  }
}
JSON
then
  echo "Expected PlanFi to reject BIP-39 seed phrase in custodyNote" >&2
  exit 1
fi
```

Before adding unvalued `note-1`, `ops household-currency-report` sums `budget-opening` (`$10,000.00`), `other-asset/boat-1` (observable `$0.00`), and `other-asset/llc-1` (`$25,000.07`, excluding `costBasisUsd`) to `netWorth: known $35,000.07`. Once `note-1` is added without a valuation, PlanFi withholds `netWorth` instead of coercing it to `$0.00`:

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "asOf": "2026-06-30",
    "currency": "USD",
    "knownNetWorth": {"currency": "USD", "amount": "35000.07"},
    "missingAccountCount": 1,
    "netWorth": {"status": "unknown", "reason": "incomplete-inputs"}
  }
}
```

Next, wire per-house operational plumbing for two properties—a fully documented `main-home` (with a bidirectionally linked mortgage `mtg-1`, PMI `$125.00/mo` for 24 months starting `2024-06-01`, May 2026 loan payment, credit card holder/autopay metadata, weekly/monthly/quarterly/annual utilities plus an ended gas plan, verified `deed` and `capital_improvement` `DocumentRef` entries, and a verified C1 `OwnershipEdge`) and an incomplete `cabin`—then run `ops property-summary` across the 23-month (`2026-05-15`) and 24-month (`2026-06-15`) PMI boundary:

```sh
# 4. Record household person entities, mortgage mtg-1, and main-home with §121 basis adjustment.
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2024-06-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2024-06-01","payload":{"id":"ren","kind":"person","displayName":"Ren Rivera"}}
JSON
./planfi --db "$db" --json ops save-lender-loan <<'JSON'
{
  "id": "mtg-1",
  "date": "2024-06-01",
  "principal": {"currency": "USD", "amount": "400000.00"},
  "openingEscrow": {"currency": "USD", "amount": "2400.00"},
  "originalTermMonths": 360,
  "monthlyPI": {"currency": "USD", "amount": "2398.20"},
  "pmi": {"monthly": {"currency": "USD", "amount": "125.00"}, "months": 24},
  "autopayAccountId": "joint-checking"
}
JSON
./planfi --db "$db" --json ops save-real-estate-property <<'JSON'
{
  "property": {
    "id": "main-home",
    "name": "Main Street Home",
    "kind": "primary_residence",
    "owner": "Alex & Ren",
    "purchaseDate": "2024-06-01",
    "purchasePrice": {"currency": "USD", "amount": "500000.00"},
    "closingCosts": {"currency": "USD", "amount": "12500.00"},
    "capitalImprovements": {"currency": "USD", "amount": "15000.00"},
    "costBasisAdjustmentUsd": {"currency": "USD", "amount": "3250.50"},
    "primaryResidenceStartDate": "2024-06-01",
    "primaryResidenceEndDate": "2026-06-15",
    "lenderLoanId": "mtg-1"
  }
}
JSON

# Also link mtg-1.propertyId -> main-home (property-summary deduplicates by loanId).
mtg_rev=$(printf '{}' | ./planfi --db "$db" --json ops list-lender-loans | sed -n 's/.*"revision":"\([^"]*\)".*/\1/p')
./planfi --db "$db" --json ops save-lender-loan <<JSON
{
  "id": "mtg-1",
  "date": "2024-06-01",
  "principal": {"currency": "USD", "amount": "400000.00"},
  "openingEscrow": {"currency": "USD", "amount": "2400.00"},
  "originalTermMonths": 360,
  "monthlyPI": {"currency": "USD", "amount": "2398.20"},
  "pmi": {"monthly": {"currency": "USD", "amount": "125.00"}, "months": 24},
  "propertyId": "main-home",
  "autopayAccountId": "joint-checking",
  "revision": "$mtg_rev"
}
JSON

# Record May 1, 2026 mortgage payment ($500.00 P / $1,898.20 I / $600.00 E).
posting_json=$(./planfi --db "$db" --json ops save-manual-posting <<'JSON'
{
  "id": "mtg-pay-may",
  "destination": "joint-checking",
  "date": "2026-05-01",
  "payee": "First Mortgage Servicer",
  "amount": {"currency": "USD", "amount": "-2998.20"}
}
JSON
)
posting_fit=$(printf '%s' "$posting_json" | sed -n 's/.*"fitId":"\([^"]*\)".*/\1/p')
posting_rev=$(printf '%s' "$posting_json" | sed -n 's/.*"revision":"\([^"]*\)".*/\1/p')
./planfi --db "$db" --json ops record-loan-payment <<JSON
{
  "loanId": "mtg-1",
  "destination": "joint-checking",
  "fitId": "$posting_fit",
  "revision": "$posting_rev",
  "principal": {"currency": "USD", "amount": "500.00"},
  "interest": {"currency": "USD", "amount": "1898.20"},
  "escrow": {"currency": "USD", "amount": "600.00"}
}
JSON

# 5. Save cards with holder/autopay metadata, inspect with list-cards, and attach per-house bills.
./planfi --db "$db" --json ops save-card <<'JSON'
{
  "id": "everyday",
  "name": "Everyday Rewards",
  "closingDay": 25,
  "paymentDay": 18,
  "autopayAccountId": "joint-checking",
  "primaryHolderEntityRef": "entity:alex",
  "authorizedUserEntityRefs": ["entity:ren"]
}
JSON
./planfi --db "$db" --json ops save-card <<'JSON'
{
  "id": "cabin-card",
  "name": "Cabin Card",
  "closingDay": 20,
  "paymentDay": 15
}
JSON
printf '{}' | ./planfi --db "$db" --json ops list-cards

./planfi --db "$db" --json ops save-entry <<'JSON'
{
  "entry": {
    "id": "electric",
    "name": "City Electric",
    "kind": "expense",
    "category": "utilities",
    "cardId": "everyday",
    "frequency": "monthly",
    "startDate": "2026-01-01",
    "amount": {"currency": "USD", "amount": "149.99"},
    "obligationMeta": {
      "linkedPropertyId": "main-home",
      "provider": "City Power",
      "accountNumberLast4": "4821",
      "autopay": true,
      "paymentMethodRef": "card:everyday",
      "portalUrl": "https://power.example.invalid/pay"
    }
  }
}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{
  "entry": {
    "id": "water",
    "name": "City Water",
    "kind": "expense",
    "category": "utilities",
    "frequency": "quarterly",
    "startDate": "2026-01-01",
    "amount": {"currency": "USD", "amount": "100.01"},
    "obligationMeta": {
      "linkedPropertyId": "main-home",
      "provider": "Metro Water",
      "autopay": true,
      "paymentMethodRef": "account:joint-checking"
    }
  }
}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{
  "entry": {
    "id": "lawn",
    "name": "Lawn Service",
    "kind": "expense",
    "category": "maintenance",
    "frequency": "weekly",
    "startDate": "2026-01-01",
    "amount": {"currency": "USD", "amount": "45.00"},
    "obligationMeta": {
      "linkedPropertyId": "main-home",
      "provider": "Green Lawn",
      "autopay": true,
      "paymentMethodRef": "account:joint-checking"
    }
  }
}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{
  "entry": {
    "id": "hoa",
    "name": "HOA Annual Dues",
    "kind": "expense",
    "category": "hoa",
    "frequency": "annual",
    "startDate": "2026-01-01",
    "amount": {"currency": "USD", "amount": "600.00"},
    "obligationMeta": {
      "linkedPropertyId": "main-home",
      "provider": "Main Street HOA",
      "autopay": true,
      "paymentMethodRef": "account:joint-checking"
    }
  }
}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{
  "entry": {
    "id": "ended-gas",
    "name": "Old Gas Plan",
    "kind": "expense",
    "category": "utilities",
    "frequency": "monthly",
    "startDate": "2025-01-01",
    "endDate": "2025-12-31",
    "amount": {"currency": "USD", "amount": "80.00"},
    "obligationMeta": {
      "linkedPropertyId": "main-home",
      "provider": "Old Gas",
      "autopay": true,
      "paymentMethodRef": "account:joint-checking"
    }
  }
}
JSON

# 6. Link verified deed + capital_improvement docs and C1 OwnershipEdge to main-home,
#    and add an incomplete second property (cabin) to verify multi-property gap isolation.
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "main-deed",
    "kind": "deed",
    "title": "Main Home Deed",
    "uri": "file:///demo/main-deed.pdf",
    "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "effectiveDate": "2024-06-01",
    "verifiedAt": "2026-05-01T12:00:00Z",
    "linkedRefs": ["property:main-home"]
  }
}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "id": "main-roof",
    "kind": "capital_improvement",
    "title": "Roof Replacement Receipt",
    "uri": "file:///demo/main-roof.pdf",
    "sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    "effectiveDate": "2025-07-01",
    "verifiedAt": "2026-05-01T12:00:00Z",
    "linkedRefs": ["property:main-home"]
  }
}
JSON
./planfi --db "$db" --json ops save-ownership-edge <<'JSON'
{
  "effectiveAt": "2026-05-01",
  "payload": {
    "assetRef": "property:main-home",
    "currentTitling": {"kind": "joint", "holderRefs": ["entity:alex", "entity:ren"]},
    "targetTitling": {"kind": "joint", "holderRefs": ["entity:alex", "entity:ren"]},
    "fundingStatus": "intentionally_outside",
    "owners": [
      {"entityRef": "entity:alex", "bps": 5000},
      {"entityRef": "entity:ren", "bps": 5000}
    ],
    "beneficiaries": {"applicability": "not_applicable"},
    "transferEvidence": "survivorship",
    "verifiedAsOf": "2026-05-01"
  }
}
JSON
./planfi --db "$db" --json ops save-real-estate-property <<'JSON'
{
  "property": {
    "id": "cabin",
    "name": "Pine Lake Cabin",
    "kind": "primary_residence",
    "owner": "Alex & Ren",
    "purchaseDate": "2023-06-01",
    "purchasePrice": {"currency": "USD", "amount": "200000.00"},
    "primaryResidenceStartDate": "2023-06-01",
    "primaryResidenceEndDate": "2026-06-15"
  }
}
JSON
./planfi --db "$db" --json ops save-entry <<'JSON'
{
  "entry": {
    "id": "cabin-power",
    "name": "Cabin Power",
    "kind": "expense",
    "category": "utilities",
    "cardId": "cabin-card",
    "frequency": "monthly",
    "startDate": "2026-01-01",
    "amount": {"currency": "USD", "amount": "75.00"},
    "obligationMeta": {
      "linkedPropertyId": "cabin",
      "provider": "North Electric",
      "paymentMethodRef": "card:cabin-card"
    }
  }
}
JSON

# 7. Audit main-home on 2026-05-15 (23m elapsed -> activeMonthlyPMIUsd $125.00),
#    then audit all properties on 2026-06-15 (24m elapsed -> PMI $0.00; cabin gaps isolated).
./planfi --db "$db" --json ops property-summary <<'JSON'
{"asOf":"2026-05-15","propertyId":"main-home"}
JSON
./planfi --db "$db" --json ops property-summary <<'JSON'
{"asOf":"2026-06-15"}
JSON
```

On `2026-05-15`, `main-home` returns a single deduplicated `mtg-1` (`remainingDebtUsd: $399,500.00`, `escrowBalanceUsd: $3,000.00`, `activeMonthlyPMIUsd: $125.00`), §121 `adjustedBasisUsd: $530,750.50` (`basisAuditStatus: "documented"` with `main-roof` redacted of raw `file:///` paths), `activeBillCount: 4` (`ended-gas` excluded), `annualizedRecurringBillsUsd: $5,139.92`, `monthlyEquivalentRecurringBillsUsd: $428.33` (sum-then-divide), and `completeness: {complete: true, gaps: []}`.

On `2026-06-15` (24 elapsed months since `2024-06-01`), `ops property-summary` returns `[cabin, main-home]`: `main-home` drops `activeMonthlyPMIUsd` to `$0.00` while remaining `complete: true`, and `cabin` isolates its four sorted gaps (`missing_card_autopay`, `missing_deed`, `missing_ownership_edge`, `unconfigured_bill_autopay`) with `complete: false`.

**Offline, non-custodial, and non-bill-pay limits:** PlanFi never stores cryptocurrency seed phrases, BIP-39 mnemonics, private keys, or utility portal credentials, never scrapes Zillow/KBB for valuations, and never initiates automated bill payments. All C3 operational metadata is strictly optional and leaves existing Budget, card, loan, forecast, and review calculations at an exact `$0.00` (0-cent) replay delta.
