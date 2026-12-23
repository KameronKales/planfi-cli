-- Dual-table current and append-only versioned revision storage for C10 HouseholdGoal,
-- HouseholdLifeEvent, and BaselineFinancialPlan domains:
-- household_goal/household_goal_revision, household_life_event/household_life_event_revision,
-- and baseline_plan/baseline_plan_revision.
-- Strictly additive: zero existing tables altered/dropped, zero historical rows rewritten.

CREATE TABLE household_goal (
  id TEXT PRIMARY KEY NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json))
) STRICT;

CREATE TABLE household_goal_revision (
  id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (id, revision_key)
) STRICT;

CREATE TABLE household_life_event (
  id TEXT PRIMARY KEY NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json))
) STRICT;

CREATE TABLE household_life_event_revision (
  id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (id, revision_key)
) STRICT;

CREATE TABLE baseline_plan (
  id TEXT PRIMARY KEY NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json))
) STRICT;

CREATE TABLE baseline_plan_revision (
  id TEXT NOT NULL,
  revision_key TEXT NOT NULL,
  revision INTEGER NOT NULL CHECK (revision > 0),
  envelope_json TEXT NOT NULL CHECK (json_valid(envelope_json)),
  PRIMARY KEY (id, revision_key)
) STRICT;
