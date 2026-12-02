-- Household-owned inventory is independent of scenario-specific projected accounts.
CREATE TABLE investment_account (
  id TEXT PRIMARY KEY,
  revision INTEGER NOT NULL CHECK (revision > 0),
  account_json TEXT NOT NULL CHECK (json_valid(account_json))
) STRICT;
