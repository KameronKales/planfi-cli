-- Store original household currency observations separately from USD projections.
CREATE TABLE household_currency_record (
  kind TEXT NOT NULL,
  id TEXT NOT NULL,
  document TEXT NOT NULL CHECK (json_valid(document)),
  PRIMARY KEY (kind, id)
) STRICT;
