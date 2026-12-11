-- Store saved household HSA qualified medical expense receipts with optimistic revisions.
CREATE TABLE hsa_receipt (
  id TEXT PRIMARY KEY,
  revision INTEGER NOT NULL CHECK (revision > 0),
  receipt_json TEXT NOT NULL CHECK (json_valid(receipt_json))
) STRICT;
