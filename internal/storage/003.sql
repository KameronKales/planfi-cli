-- Existing quotes have an unknown observation time. Preserve that distinction.
ALTER TABLE quote ADD COLUMN as_of TEXT;
ALTER TABLE quote ADD COLUMN source TEXT NOT NULL DEFAULT 'legacy';
CREATE TABLE reference_data (
  kind TEXT PRIMARY KEY CHECK(kind IN ('history','rentals')),
  provider TEXT NOT NULL,
  loaded_at TEXT NOT NULL,
  payload BLOB NOT NULL
) STRICT;
