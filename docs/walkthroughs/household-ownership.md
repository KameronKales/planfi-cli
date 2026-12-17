# Audit household ownership, trust funding, and beneficiaries

This walkthrough records a synthetic household's entities, joint revocable trust, minor-child guardianship will, native assets, and ownership edges in a temporary SQLite database, runs `ops audit-ownership` before and after retitling the home into the trust and adding POD/TOD transfer evidence on an individual brokerage account, and verifies that an invalid `10001`-bps beneficiary split fails closed without mutating persisted state.

```sh
set -eu
db="$(mktemp -d)/household-ownership.sqlite"

# 1. Record household entities (four people and one revocable trust).
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"ren","kind":"person","displayName":"Ren Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"kit","kind":"person","displayName":"Kit Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"jo","kind":"person","displayName":"Jo Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"elm","kind":"trust","displayName":"Elm Family Revocable Trust"}}
JSON

# 2. Record the joint revocable trust (co-grantors/co-trustees at priority 1,
#    successor trustee at priority 2) and will naming Jo guardian for minor Kit.
./planfi --db "$db" --json ops save-estate-instrument <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "id": "elm-trust",
    "kind": "revocable_trust",
    "subjectRefs": ["entity:elm"],
    "appointments": [
      {"role": "grantor", "entityRef": "entity:alex", "priority": 1},
      {"role": "grantor", "entityRef": "entity:ren", "priority": 1},
      {"role": "trustee", "entityRef": "entity:alex", "priority": 1},
      {"role": "trustee", "entityRef": "entity:ren", "priority": 1},
      {"role": "successor_trustee", "entityRef": "entity:jo", "priority": 2}
    ]
  }
}
JSON
./planfi --db "$db" --json ops save-estate-instrument <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "id": "alex-will",
    "kind": "will",
    "subjectRefs": ["entity:alex"],
    "appointments": [
      {"role": "executor", "entityRef": "entity:ren", "priority": 1},
      {"role": "guardian", "entityRef": "entity:jo", "priority": 1, "wardRef": "entity:kit"}
    ]
  }
}
JSON

# 3. Record native household assets: primary residence, $10.07 Roth IRA, and individual brokerage.
./planfi --db "$db" --json ops save-real-estate-property <<'JSON'
{
  "property": {
    "id": "home",
    "name": "Elm Street Home",
    "kind": "primary_residence",
    "owner": "Alex & Ren",
    "purchaseDate": "2020-05-01",
    "purchasePrice": {"currency": "USD", "amount": "550000.00"},
    "primaryResidenceStartDate": "2020-05-01",
    "primaryResidenceEndDate": "2026-06-01"
  }
}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "account": {
    "id": "ira-1007",
    "name": "Alex Roth IRA",
    "owners": ["Alex"],
    "institution": "Example Custodian",
    "kind": "roth-ira",
    "asOf": "2026-06-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "10.07"}}
  }
}
JSON
./planfi --db "$db" --json ops save-investment-account <<'JSON'
{
  "account": {
    "id": "broker-solo",
    "name": "Alex Individual Brokerage",
    "owners": ["Alex"],
    "institution": "Example Custodian",
    "kind": "brokerage",
    "asOf": "2026-06-01",
    "balance": {"status": "known", "value": {"currency": "USD", "amount": "25000.00"}}
  }
}
JSON

# 4. Record initial ownership edges:
#    - Home is still titled jointly (pending trust deed) with survivorship.
#    - Roth IRA stays individual with an exact 3333+3333+3334 bps contingent split.
#    - Individual brokerage has transferEvidence: "none".
./planfi --db "$db" --json ops save-ownership-edge <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "assetRef": "property:home",
    "currentTitling": {"kind": "joint", "holderRefs": ["entity:alex", "entity:ren"]},
    "targetTitling": {"kind": "trust", "holderRefs": ["entity:elm"]},
    "fundingStatus": "pending",
    "owners": [
      {"entityRef": "entity:alex", "bps": 5000},
      {"entityRef": "entity:ren", "bps": 5000}
    ],
    "beneficiaries": {"applicability": "not_applicable"},
    "transferEvidence": "survivorship",
    "verifiedAsOf": "2026-06-01"
  }
}
JSON
./planfi --db "$db" --json ops save-ownership-edge <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "assetRef": "account:ira-1007",
    "currentTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
    "targetTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
    "fundingStatus": "intentionally_outside",
    "owners": [{"entityRef": "entity:alex", "bps": 10000}],
    "beneficiaries": {
      "applicability": "designated",
      "primary": [{"entityRef": "entity:ren", "bps": 10000}],
      "contingent": [
        {"entityRef": "entity:elm", "bps": 3333},
        {"entityRef": "entity:jo", "bps": 3333},
        {"entityRef": "entity:kit", "bps": 3334}
      ]
    },
    "verifiedAsOf": "2026-06-01"
  }
}
JSON
./planfi --db "$db" --json ops save-ownership-edge <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "payload": {
    "assetRef": "account:broker-solo",
    "currentTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
    "targetTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
    "fundingStatus": "intentionally_outside",
    "owners": [{"entityRef": "entity:alex", "bps": 10000}],
    "beneficiaries": {"applicability": "not_applicable"},
    "transferEvidence": "none",
    "verifiedAsOf": "2026-06-01"
  }
}
JSON

# 5. Run the before audit (read-only snapshot).
echo '{}' | ./planfi --db "$db" --json ops audit-ownership
```

Before funding the deed or adding POD/TOD transfer evidence, `audit-ownership` reports `complete: true`, `assetsReviewed: 3`, and three deterministic findings:

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "complete": true,
    "assetsReviewed": 3,
    "findings": [
      {
        "ref": "account:broker-solo",
        "code": "potential_probate_review",
        "path": "/transferEvidence"
      },
      {
        "ref": "account:ira-1007",
        "code": "individual_designation_recorded",
        "path": "/beneficiaries"
      },
      {
        "ref": "property:home",
        "code": "pending_trust_retitling",
        "path": "/currentTitling"
      }
    ]
  }
}
```

Next, confirm that invalid basis-point totals (`10001` bps) fail closed without mutating the store, then record the funded trust deed (`expectedRevision: "1"`) and POD/TOD designation (`expectedRevision: "1"`) and re-run `audit-ownership`:

```sh
# 6. Invalid basis-point splits (10001 bps) fail closed at /payload/beneficiaries/primary.
if ./planfi --db "$db" --json ops save-ownership-edge <<'JSON'
{
  "effectiveAt": "2026-06-02",
  "expectedRevision": "1",
  "payload": {
    "assetRef": "account:ira-1007",
    "currentTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
    "targetTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
    "fundingStatus": "intentionally_outside",
    "owners": [{"entityRef": "entity:alex", "bps": 10000}],
    "beneficiaries": {
      "applicability": "designated",
      "primary": [
        {"entityRef": "entity:ren", "bps": 3333},
        {"entityRef": "entity:kit", "bps": 3333},
        {"entityRef": "entity:jo", "bps": 3335}
      ]
    },
    "verifiedAsOf": "2026-06-02"
  }
}
JSON
then
  echo "Expected PlanFi to reject 10001 bps" >&2
  exit 1
fi

# 7. Record the funded trust deed for property:home and POD/TOD for account:broker-solo.
./planfi --db "$db" --json ops save-ownership-edge <<'JSON'
{
  "effectiveAt": "2026-06-02",
  "expectedRevision": "1",
  "payload": {
    "assetRef": "property:home",
    "currentTitling": {"kind": "trust", "holderRefs": ["entity:elm"]},
    "targetTitling": {"kind": "trust", "holderRefs": ["entity:elm"]},
    "fundingStatus": "funded",
    "owners": [{"entityRef": "entity:elm", "bps": 10000}],
    "beneficiaries": {"applicability": "not_applicable"},
    "transferEvidence": "none",
    "verifiedAsOf": "2026-06-02"
  }
}
JSON
./planfi --db "$db" --json ops save-ownership-edge <<'JSON'
{
  "effectiveAt": "2026-06-02",
  "expectedRevision": "1",
  "payload": {
    "assetRef": "account:broker-solo",
    "currentTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
    "targetTitling": {"kind": "individual", "holderRefs": ["entity:alex"]},
    "fundingStatus": "intentionally_outside",
    "owners": [{"entityRef": "entity:alex", "bps": 10000}],
    "beneficiaries": {"applicability": "not_applicable"},
    "transferEvidence": "pod_tod",
    "verifiedAsOf": "2026-06-02"
  }
}
JSON

# 8. Re-run the after audit: pending_trust_retitling and potential_probate_review clear.
echo '{}' | ./planfi --db "$db" --json ops audit-ownership
```

After both updates commit at revision `"2"`, `audit-ownership` confirms both findings cleared while preserving the retirement designation record (and leaving the `$10.07` Roth IRA balance untouched):

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "complete": true,
    "assetsReviewed": 3,
    "findings": [
      {
        "ref": "account:ira-1007",
        "code": "individual_designation_recorded",
        "path": "/beneficiaries"
      }
    ]
  }
}
```

**Non-legal audit limits:** `audit-ownership` checks only structured household records (`HouseholdEntity`, `EstateInstrument`, and `OwnershipEdge`) against deterministic titling, basis-point, beneficiary, and transfer-evidence rules. It does not draft legal documents, verify notarization or deed recording, or determine state-specific probate law.
