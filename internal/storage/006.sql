-- Keep archived scenarios and their historical records available for inspection.
ALTER TABLE scenario ADD COLUMN archived_at TEXT;
