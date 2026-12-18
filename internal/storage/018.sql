-- Dual-table current and append-only versioned revision storage for C5 HouseholdMandate singleton domain:
-- household_mandate and household_mandate_revision.
-- Strictly additive: zero existing tables altered/dropped, zero historical rows rewritten.

CREATE TABLE household_mandate (
  id TEXT PRIMARY KEY NOT NULL CHECK (id = 'default'),
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json))
) STRICT;

CREATE TABLE household_mandate_revision (
  id TEXT NOT NULL CHECK (id = 'default'),
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (id, revision_key)
) STRICT;
