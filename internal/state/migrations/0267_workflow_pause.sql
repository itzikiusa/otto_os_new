-- Fresh Go profiles. Adopted release profiles already have these in signed 0233.
ALTER TABLE workflow_runs ADD COLUMN hold_json TEXT;
ALTER TABLE workflow_runs ADD COLUMN overview_json TEXT;
ALTER TABLE workflow_runs ADD COLUMN attention INTEGER NOT NULL DEFAULT 0;
