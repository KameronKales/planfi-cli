-- Dual-table current and append-only versioned revision storage for TaxYearPosition:
-- tax_year_position / tax_year_position_revision.
-- Strictly additive: zero existing tables altered/dropped, zero historical rows rewritten.

CREATE TABLE tax_year_position (
  id TEXT PRIMARY KEY NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json))
) STRICT;

CREATE TABLE tax_year_position_revision (
  id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (id, revision_key)
) STRICT;
