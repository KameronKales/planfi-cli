# Track document provenance, advisor contacts, and audit history

This walkthrough creates a temporary synthetic SQLite household, records local document metadata (`file:///` URI + SHA-256 digest without storing binary PDFs) and a linked trusted advisor contact, checks freshness across an inclusive expiry boundary (`2026-06-30` current -> `2026-07-01` expired -> verified renewal), confirms that an invalid remote `https://` URI fails closed without mutating stored state, and follows an `ops audit-log` `sourceDocId` entry back to its source document with `ops get-document-ref`.

```sh
set -eu
db="$(mktemp -d)/document-provenance.sqlite"

# 1. Record synthetic household entities and primary residence.
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}
JSON
./planfi --db "$db" --json ops save-household-entity <<'JSON'
{"effectiveAt":"2026-06-01","payload":{"id":"ren","kind":"person","displayName":"Ren Rivera"}}
JSON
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

# 2. Save document metadata (portable file:/// URIs + lowercase SHA-256; no disk I/O):
#    - policy-home-2026: verified, expires inclusively on 2026-06-30
#    - home-deed-2026: unverified (verifiedAt omitted)
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "actorEntityId": "alex",
  "payload": {
    "id": "policy-home-2026",
    "kind": "policy_dec",
    "title": "Homeowners Policy Declarations",
    "uri": "file:///demo/vault/home-policy-2026.pdf",
    "sha256": "1111111111111111111111111111111111111111111111111111111111111111",
    "effectiveDate": "2026-06-01",
    "expiresOn": "2026-06-30",
    "verifiedAt": "2026-06-01T12:00:00Z",
    "linkedRefs": ["policy:home"]
  }
}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "actorEntityId": "alex",
  "payload": {
    "id": "home-deed-2026",
    "kind": "deed",
    "title": "Elm Street Home Recorded Deed",
    "uri": "file:///demo/vault/home-deed.pdf",
    "sha256": "2222222222222222222222222222222222222222222222222222222222222222",
    "effectiveDate": "2026-06-01",
    "linkedRefs": ["property:home"]
  }
}
JSON

# 3. Save a linked trusted advisor contact citing home-deed-2026 as sourceDocId.
./planfi --db "$db" --json ops save-advisor-contact <<'JSON'
{
  "effectiveAt": "2026-06-01",
  "actorEntityId": "alex",
  "sourceDocId": "home-deed-2026",
  "payload": {
    "id": "cpa-pat",
    "role": "cpa",
    "name": "Pat Chen",
    "firm": "Example Tax Advisory",
    "email": "pat@example.invalid",
    "phone": "555-0100",
    "notes": "Annual federal return and closing-statement review.",
    "linkedRefs": ["doc:home-deed-2026", "property:home"]
  }
}
JSON

# 4. Check freshness on 2026-06-30 (inclusive expiry date).
./planfi --db "$db" --json ops check-documents <<'JSON'
{
  "asOf": "2026-06-30",
  "requirements": [
    {"kind": "policy_dec", "linkedRef": "policy:home"},
    {"kind": "deed", "linkedRef": "property:home"},
    {"kind": "1040", "linkedRef": "entity:ren", "taxYear": 2025}
  ]
}
JSON
```

On `2026-06-30`, `policy:home` is still `current` (because `expiresOn` is inclusive), `property:home` is `unverified`, and Ren's 2025 Form 1040 is `missing` (`complete: false`), with zero local URIs or advisor contact details in the output:

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "asOf": "2026-06-30",
    "complete": false,
    "checks": [
      {
        "requirement": {"kind": "policy_dec", "linkedRef": "policy:home"},
        "status": "current",
        "documentIds": ["policy-home-2026"]
      },
      {
        "requirement": {"kind": "deed", "linkedRef": "property:home"},
        "status": "unverified",
        "documentIds": ["home-deed-2026"]
      },
      {
        "requirement": {"kind": "1040", "linkedRef": "entity:ren", "taxYear": 2025},
        "status": "missing",
        "documentIds": []
      }
    ]
  }
}
```

Next, advance `asOf` by one day to `2026-07-01` to cross the expiry boundary (`policy:home` becomes `expired`), confirm that a remote `https://` URI fails closed without mutating the store, renew the policy and verify the deed at `expectedRevision: "1"`, and confirm the checklist clears to `complete: true`:

```sh
# 5. Cross the expiry boundary on 2026-07-01: policy:home is now expired.
./planfi --db "$db" --json ops check-documents <<'JSON'
{
  "asOf": "2026-07-01",
  "requirements": [
    {"kind": "policy_dec", "linkedRef": "policy:home"},
    {"kind": "deed", "linkedRef": "property:home"}
  ]
}
JSON

# 6. Remote https:// URIs fail closed at /payload/uri without appending an audit revision.
if ./planfi --db "$db" --json ops save-document-ref <<'JSON'
{
  "effectiveAt": "2026-07-01",
  "expectedRevision": "1",
  "actorEntityId": "alex",
  "payload": {
    "id": "policy-home-2026",
    "kind": "policy_dec",
    "title": "Rejected Remote Policy URL",
    "uri": "https://example.invalid/home-policy-2027.pdf",
    "sha256": "3333333333333333333333333333333333333333333333333333333333333333",
    "effectiveDate": "2026-07-01",
    "expiresOn": "2027-06-30",
    "verifiedAt": "2026-07-01T09:00:00Z",
    "linkedRefs": ["policy:home"]
  }
}
JSON
then
  echo "Expected PlanFi to reject remote https:// document URI" >&2
  exit 1
fi

# 7. Renew the policy and verify the deed at expectedRevision "1" -> revision "2".
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{
  "effectiveAt": "2026-07-01",
  "expectedRevision": "1",
  "actorEntityId": "alex",
  "payload": {
    "id": "policy-home-2026",
    "kind": "policy_dec",
    "title": "Homeowners Policy Declarations Renewed",
    "uri": "file:///demo/vault/home-policy-2027.pdf",
    "sha256": "3333333333333333333333333333333333333333333333333333333333333333",
    "effectiveDate": "2026-07-01",
    "expiresOn": "2027-06-30",
    "verifiedAt": "2026-07-01T09:00:00Z",
    "linkedRefs": ["policy:home"]
  }
}
JSON
./planfi --db "$db" --json ops save-document-ref <<'JSON'
{
  "effectiveAt": "2026-07-01",
  "expectedRevision": "1",
  "actorEntityId": "alex",
  "payload": {
    "id": "home-deed-2026",
    "kind": "deed",
    "title": "Elm Street Home Recorded Deed",
    "uri": "file:///demo/vault/home-deed.pdf",
    "sha256": "2222222222222222222222222222222222222222222222222222222222222222",
    "effectiveDate": "2026-06-01",
    "verifiedAt": "2026-07-01T09:05:00Z",
    "linkedRefs": ["property:home"]
  }
}
JSON

# 8. Re-run check-documents on 2026-07-01: both requirements are now current (complete: true).
./planfi --db "$db" --json ops check-documents <<'JSON'
{
  "asOf": "2026-07-01",
  "requirements": [
    {"kind": "policy_dec", "linkedRef": "policy:home"},
    {"kind": "deed", "linkedRef": "property:home"}
  ]
}
JSON
```

After renewal and verification commit at revision `"2"`, `check-documents` reports `complete: true`:

```json
{
  "apiVersion": 1,
  "ok": true,
  "result": {
    "asOf": "2026-07-01",
    "complete": true,
    "checks": [
      {
        "requirement": {"kind": "policy_dec", "linkedRef": "policy:home"},
        "status": "current",
        "documentIds": ["policy-home-2026"]
      },
      {
        "requirement": {"kind": "deed", "linkedRef": "property:home"},
        "status": "current",
        "documentIds": ["home-deed-2026"]
      }
    ]
  }
}
```

Finally, query `ops audit-log` by `sourceDocId` to trace which household records cited `home-deed-2026` (metadata-only, omitting URIs and contact PII) and follow `sourceDocId` back to the full local reference via `ops get-document-ref`:

```sh
# 9. Trace provenance via metadata-only audit-log filtered by sourceDocId.
./planfi --db "$db" --json ops audit-log <<'JSON'
{"sourceDocId":"home-deed-2026"}
JSON

# 10. Follow sourceDocId ("home-deed-2026") back to the active DocumentRef envelope.
./planfi --db "$db" --json ops get-document-ref <<'JSON'
{"id":"home-deed-2026"}
JSON
```

`audit-log` returns the metadata-only revision envelope for `advisor-contact/cpa-pat` (with its UTC `recordedAt` timestamp, `actorEntityId: "alex"`, and `sourceDocId: "home-deed-2026"`—never advisor email, phone, notes, or document URIs), and `get-document-ref` resolves `"home-deed-2026"` back to its verified local `file:///demo/vault/home-deed.pdf` pointer and SHA-256 digest.

**Local-metadata and non-legal limits:** PlanFi stores validated document metadata (`file:///` URIs, caller-supplied SHA-256 digests, dates, and canonical `AssetRef` links) rather than binary PDF blobs, performs zero filesystem or network I/O during `check-documents`, and does not certify legal execution, notarization, deed recording, or statutory tax-filing deadlines.
