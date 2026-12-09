-- Store saved household real estate properties with optimistic revisions.
CREATE TABLE real_estate_property (
  id TEXT PRIMARY KEY,
  revision INTEGER NOT NULL CHECK (revision > 0),
  property_json TEXT NOT NULL CHECK (json_valid(property_json))
) STRICT;
