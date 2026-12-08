-- Fresh Go profiles need the named-project table and index from release 0216.
-- The signed release already installs these through its original registry.

CREATE TABLE IF NOT EXISTS ide_named_projects (
    id            TEXT PRIMARY KEY DEFAULT '',
    owner_user_id TEXT NOT NULL DEFAULT '',
    name          TEXT NOT NULL DEFAULT '',
    primary_root  TEXT NOT NULL DEFAULT '',
    folders_json  TEXT NOT NULL DEFAULT '[]',
    pinned        INTEGER NOT NULL DEFAULT 0,
    updated_at    TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_ide_named_projects_owner
    ON ide_named_projects(owner_user_id, updated_at DESC);
