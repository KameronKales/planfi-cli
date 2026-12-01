CREATE TABLE IF NOT EXISTS plan (id TEXT PRIMARY KEY, revision TEXT NOT NULL, payload TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS history_start (singleton INTEGER PRIMARY KEY CHECK(singleton=1), since_ms INTEGER NOT NULL);
INSERT OR IGNORE INTO history_start VALUES(1,CAST(unixepoch('subsec')*1000 AS INTEGER));
CREATE TABLE IF NOT EXISTS plan_history (seq INTEGER PRIMARY KEY, at_ms INTEGER NOT NULL, actor TEXT NOT NULL DEFAULT 'unattributed', id TEXT NOT NULL, old_payload TEXT, new_payload TEXT);
CREATE TRIGGER IF NOT EXISTS history_INSERT AFTER INSERT ON plan BEGIN
  INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(CAST(unixepoch('subsec')*1000 AS INTEGER),NEW.id,NULL,NEW.payload);
END;
CREATE TRIGGER IF NOT EXISTS history_UPDATE AFTER UPDATE ON plan BEGIN
  INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(CAST(unixepoch('subsec')*1000 AS INTEGER),NEW.id,OLD.payload,NEW.payload);
END;
CREATE TRIGGER IF NOT EXISTS history_DELETE AFTER DELETE ON plan BEGIN
  INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(CAST(unixepoch('subsec')*1000 AS INTEGER),OLD.id,OLD.payload,NULL);
END;

CREATE TABLE scenario (
  id TEXT PRIMARY KEY CHECK(length(id)>0),
  name TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1 CHECK(revision>0)
) STRICT;
CREATE TABLE scenario_assumption (
  scenario_id TEXT NOT NULL REFERENCES scenario(id) ON DELETE CASCADE,
  field TEXT NOT NULL CHECK(field NOT IN ('cash','stocks')),
  value TEXT NOT NULL CHECK(json_valid(value)),
  PRIMARY KEY(scenario_id,field)
) STRICT;
CREATE TABLE scenario_account (
  scenario_id TEXT NOT NULL REFERENCES scenario(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK(kind IN ('cash','stocks')),
  assumptions TEXT NOT NULL CHECK(json_valid(assumptions)),
  initial_usd REAL GENERATED ALWAYS AS (json_extract(assumptions,'$.initialValue')) VIRTUAL,
  monthly_contribution_usd REAL GENERATED ALWAYS AS (json_extract(assumptions,'$.monthlyContribution')) VIRTUAL,
  annual_growth REAL GENERATED ALWAYS AS (json_extract(assumptions,'$.annualAppreciationRate')) VIRTUAL,
  PRIMARY KEY(scenario_id,kind)
) STRICT;
CREATE TABLE quote (symbol TEXT PRIMARY KEY, price_usd REAL NOT NULL CHECK(price_usd>0)) STRICT;
-- Retain all browser export sections and model metadata for exact recovery.
CREATE TABLE browser_backup (sha256 TEXT PRIMARY KEY, original BLOB NOT NULL) STRICT;
CREATE VIEW cash_balance AS
  SELECT 'budget' AS source, NULL AS scenario_id, json_extract(payload,'$.as_of') AS as_of,
    json_extract(payload,'$.cash_cents') / 100.0 AS amount_usd FROM plan WHERE id='@cash'
  UNION ALL
  SELECT 'invest', scenario_id, NULL, initial_usd FROM scenario_account WHERE kind='cash';
CREATE TABLE import_receipt (
  kind TEXT NOT NULL, target TEXT NOT NULL, sha256 TEXT NOT NULL,
  PRIMARY KEY(kind,target,sha256)
) STRICT;
CREATE VIEW imported_net_worth AS
  SELECT b.sha256, json_extract(j.value,'$.id') AS id,
    json_extract(j.value,'$.date') AS as_of, json_extract(j.value,'$.netWorth') AS net_worth_usd
  FROM browser_backup b,json_each(CAST(b.original AS TEXT),'$.data.netWorthHistory') j;
CREATE VIEW imported_check_in AS
  SELECT b.sha256, s.key AS scenario_id, json_extract(j.value,'$.timestamp') AS at_ms,
    json_extract(j.value,'$.metrics.netWorth') AS net_worth_usd, j.value AS details
  FROM browser_backup b,json_each(CAST(b.original AS TEXT),'$.data.snapshots') s,json_each(s.value) j;
