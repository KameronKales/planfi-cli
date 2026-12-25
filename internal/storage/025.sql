-- Dual-table current and append-only versioned revision storage for C11 EvidenceRef
-- and ExtractionIntake domains:
-- evidence_ref/evidence_ref_revision and extraction_intake/extraction_intake_revision.
-- Strictly additive: zero existing tables altered/dropped, zero historical rows rewritten.

CREATE TABLE evidence_ref (
  id TEXT PRIMARY KEY NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json))
) STRICT;

CREATE TABLE evidence_ref_revision (
  id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (id, revision_key)
) STRICT;

CREATE TABLE extraction_intake (
  id TEXT PRIMARY KEY NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json))
) STRICT;

CREATE TABLE extraction_intake_revision (
  id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (id, revision_key)
) STRICT;
