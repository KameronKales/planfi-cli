-- The immutable row is the idempotency key and the two sides of one posting.
CREATE TABLE account_transfer (
  id TEXT PRIMARY KEY,
  scenario_id TEXT NOT NULL REFERENCES scenario(id),
  posted_on TEXT NOT NULL,
  from_account TEXT NOT NULL,
  to_account TEXT NOT NULL,
  amount_cents INTEGER NOT NULL CHECK(amount_cents > 0),
  CHECK ((from_account IN ('cash','budget') AND to_account='brokerage')
      OR (to_account IN ('cash','budget') AND from_account='brokerage'))
) STRICT;
CREATE INDEX account_transfer_scenario_date ON account_transfer(scenario_id, posted_on, id);
CREATE TABLE brokerage_statement (
  scenario_id TEXT NOT NULL REFERENCES scenario(id),
  as_of TEXT NOT NULL,
  statement_json TEXT NOT NULL CHECK(json_valid(statement_json)),
  PRIMARY KEY(scenario_id,as_of)
) STRICT;
