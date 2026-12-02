CREATE TABLE investment_valuation (
  account_id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  account_json TEXT NOT NULL CHECK (json_valid(account_json)),
  PRIMARY KEY (account_id, revision_key)
) STRICT;
INSERT INTO investment_valuation SELECT id, printf('%020d', revision), revision, account_json FROM investment_account;

CREATE TABLE investment_flow (
  id TEXT PRIMARY KEY,
  flow_json TEXT NOT NULL CHECK (json_valid(flow_json))
) STRICT;
