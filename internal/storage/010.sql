-- Store saved household equity compensation grants with optimistic revisions.
CREATE TABLE equity_grant (
  id TEXT PRIMARY KEY,
  revision INTEGER NOT NULL CHECK (revision > 0),
  grant_json TEXT NOT NULL CHECK (json_valid(grant_json))
) STRICT;
