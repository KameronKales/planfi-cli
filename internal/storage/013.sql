-- Append-only versioned revision envelopes for the 6 mutable household domains.
-- Strictly additive: zero existing tables altered/dropped, zero historical rows rewritten.
-- Deterministic backfill sentinel: recordedAt = '1970-01-01T00:00:00Z' (never wall-clock SQL functions).

CREATE TABLE quote_observation (
  symbol TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (symbol, revision_key)
) STRICT;

INSERT INTO quote_observation (symbol, revision_key, revision, envelope_json)
SELECT
  symbol,
  '00000000000000000001',
  1,
  json_object(
    'schemaVersion', 1,
    'revision', '1',
    'status', 'active',
    'effectiveAt', CASE
      WHEN typeof(as_of) = 'text'
        AND length(as_of) >= 10
        AND substr(as_of, 1, 10) GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
        AND substr(as_of, 1, 4) != '0000'
        AND date(substr(as_of, 1, 10)) = substr(as_of, 1, 10)
      THEN substr(as_of, 1, 10)
      ELSE '1970-01-01'
    END,
    'recordedAt', '1970-01-01T00:00:00Z',
    'payload', json_object(
      'price_usd', CASE
        WHEN price_usd >= -9223372036854775808.0
          AND price_usd <= 9223372036854775807.0
          AND price_usd = CAST(price_usd AS INTEGER)
        THEN CAST(price_usd AS INTEGER)
        ELSE price_usd
      END,
      'as_of', as_of,
      'source', source
    )
  )
FROM quote;

CREATE TABLE scenario_revision (
  scenario_id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (scenario_id, revision_key)
) STRICT;

INSERT INTO scenario_revision (scenario_id, revision_key, revision, envelope_json)
SELECT
  s.id,
  printf('%020d', s.revision),
  s.revision,
  json_object(
    'schemaVersion', 1,
    'revision', CAST(s.revision AS TEXT),
    'status', 'active',
    'effectiveAt', '1970-01-01',
    'recordedAt', '1970-01-01T00:00:00Z',
    'payload', json_object(
      'name', s.name,
      'budget_cash_source', s.budget_cash_source,
      'archived_at', s.archived_at,
      'input', json(COALESCE(
        (SELECT json_group_object(k, json(v) ORDER BY k COLLATE BINARY) FROM (
          SELECT field AS k, value AS v FROM scenario_assumption WHERE scenario_id = s.id
          UNION ALL
          SELECT kind AS k, assumptions AS v FROM scenario_account WHERE scenario_id = s.id
        )),
        '{}'
      ))
    )
  )
FROM scenario s;

CREATE TABLE equity_grant_revision (
  grant_id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (grant_id, revision_key)
) STRICT;

INSERT INTO equity_grant_revision (grant_id, revision_key, revision, envelope_json)
SELECT
  id,
  printf('%020d', revision),
  revision,
  json_object(
    'schemaVersion', 1,
    'revision', CAST(revision AS TEXT),
    'status', 'active',
    'effectiveAt', CASE
      WHEN typeof(json_extract(grant_json, '$.grantDate')) = 'text'
        AND length(json_extract(grant_json, '$.grantDate')) = 10
        AND json_extract(grant_json, '$.grantDate') GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
        AND substr(json_extract(grant_json, '$.grantDate'), 1, 4) != '0000'
        AND date(json_extract(grant_json, '$.grantDate')) = json_extract(grant_json, '$.grantDate')
      THEN json_extract(grant_json, '$.grantDate')
      ELSE '1970-01-01'
    END,
    'recordedAt', '1970-01-01T00:00:00Z',
    'payload', json(grant_json)
  )
FROM equity_grant;

CREATE TABLE real_estate_property_revision (
  property_id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (property_id, revision_key)
) STRICT;

INSERT INTO real_estate_property_revision (property_id, revision_key, revision, envelope_json)
SELECT
  id,
  printf('%020d', revision),
  revision,
  json_object(
    'schemaVersion', 1,
    'revision', CAST(revision AS TEXT),
    'status', 'active',
    'effectiveAt', CASE
      WHEN typeof(json_extract(property_json, '$.purchaseDate')) = 'text'
        AND length(json_extract(property_json, '$.purchaseDate')) = 10
        AND json_extract(property_json, '$.purchaseDate') GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
        AND substr(json_extract(property_json, '$.purchaseDate'), 1, 4) != '0000'
        AND date(json_extract(property_json, '$.purchaseDate')) = json_extract(property_json, '$.purchaseDate')
      THEN json_extract(property_json, '$.purchaseDate')
      ELSE '1970-01-01'
    END,
    'recordedAt', '1970-01-01T00:00:00Z',
    'payload', json(property_json)
  )
FROM real_estate_property;

CREATE TABLE hsa_receipt_revision (
  receipt_id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (receipt_id, revision_key)
) STRICT;

INSERT INTO hsa_receipt_revision (receipt_id, revision_key, revision, envelope_json)
SELECT
  id,
  printf('%020d', revision),
  revision,
  json_object(
    'schemaVersion', 1,
    'revision', CAST(revision AS TEXT),
    'status', 'active',
    'effectiveAt', CASE
      WHEN typeof(json_extract(receipt_json, '$.serviceDate')) = 'text'
        AND length(json_extract(receipt_json, '$.serviceDate')) = 10
        AND json_extract(receipt_json, '$.serviceDate') GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
        AND substr(json_extract(receipt_json, '$.serviceDate'), 1, 4) != '0000'
        AND date(json_extract(receipt_json, '$.serviceDate')) = json_extract(receipt_json, '$.serviceDate')
      THEN json_extract(receipt_json, '$.serviceDate')
      ELSE '1970-01-01'
    END,
    'recordedAt', '1970-01-01T00:00:00Z',
    'payload', json(receipt_json)
  )
FROM hsa_receipt;

CREATE TABLE household_currency_revision (
  kind TEXT NOT NULL,
  record_id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (kind, record_id, revision_key)
) STRICT;

INSERT INTO household_currency_revision (kind, record_id, revision_key, revision, envelope_json)
SELECT
  kind,
  id,
  '00000000000000000001',
  1,
  json_object(
    'schemaVersion', 1,
    'revision', '1',
    'status', 'active',
    'effectiveAt', CASE
      WHEN kind IN ('rate', 'posting')
        AND typeof(json_extract(document, '$.date')) = 'text'
        AND length(json_extract(document, '$.date')) = 10
        AND json_extract(document, '$.date') GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
        AND substr(json_extract(document, '$.date'), 1, 4) != '0000'
        AND date(json_extract(document, '$.date')) = json_extract(document, '$.date')
      THEN json_extract(document, '$.date')
      WHEN kind = 'target'
        AND typeof(json_extract(document, '$.month')) = 'text'
        AND length(json_extract(document, '$.month')) = 7
        AND (json_extract(document, '$.month') || '-01') GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
        AND substr(json_extract(document, '$.month'), 1, 4) != '0000'
        AND date(json_extract(document, '$.month') || '-01') = (json_extract(document, '$.month') || '-01')
      THEN json_extract(document, '$.month') || '-01'
      ELSE '1970-01-01'
    END,
    'recordedAt', '1970-01-01T00:00:00Z',
    'payload', json(document)
  )
FROM household_currency_record;
