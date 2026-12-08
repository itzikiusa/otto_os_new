-- Structured Threads storage for Go rewrite profiles. Release profiles already
-- have these tables through the signed 0.7.10 registry.
-- Keep the release's final column order, defaults and foreign keys. A stray
-- object with either table name must fail the migration and leave no ledger row.
CREATE TABLE agent_runtime_sessions (
    id                  TEXT PRIMARY KEY,
    workspace_id        TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    provider            TEXT NOT NULL,
    title               TEXT NOT NULL,
    cwd                 TEXT NOT NULL,
    model               TEXT,
    native_thread_id    TEXT,
    closed              INTEGER NOT NULL DEFAULT 0,
    created_by          TEXT NOT NULL REFERENCES users(id),
    created_at          TEXT NOT NULL,
    last_active_at      TEXT NOT NULL,
    last_seq            INTEGER NOT NULL DEFAULT 0,
    seq_reserved        INTEGER NOT NULL DEFAULT 0,
    access_mode         TEXT NOT NULL DEFAULT 'approval-required',
    parent_id           TEXT,
    ui_control          TEXT,
    meta                TEXT,
    title_auto          INTEGER NOT NULL DEFAULT 0,
    effort              TEXT,
    last_turn_status    TEXT,
    last_error_class    TEXT
);

CREATE TABLE agent_runtime_entities (
    session_id   TEXT NOT NULL REFERENCES agent_runtime_sessions(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    entity_id    TEXT NOT NULL,
    sequence     INTEGER NOT NULL,
    payload_json TEXT NOT NULL,
    PRIMARY KEY (session_id, kind, entity_id)
);

CREATE INDEX idx_agent_runtime_sessions_ws ON agent_runtime_sessions(workspace_id, created_by);
CREATE INDEX idx_agent_runtime_sessions_source
    ON agent_runtime_sessions(json_extract(meta, '$.source'), workspace_id);
CREATE INDEX idx_agent_runtime_entities_seq
    ON agent_runtime_entities(session_id, kind, sequence);
CREATE INDEX idx_agent_runtime_sessions_parent ON agent_runtime_sessions(parent_id);
CREATE INDEX idx_agent_runtime_sessions_user_active
    ON agent_runtime_sessions(last_active_at DESC)
    WHERE meta IS NULL
       OR NOT json_valid(meta)
       OR json_extract(meta, '$.source') IS NULL
       OR json_extract(meta, '$.source') NOT IN ('workflow', 'review', 'review_summarizer');
CREATE INDEX idx_agent_runtime_sessions_ws_active
    ON agent_runtime_sessions(workspace_id, last_active_at DESC);
CREATE INDEX idx_agent_runtime_entities_seq_cov
    ON agent_runtime_entities(session_id, kind, sequence DESC, entity_id);
CREATE INDEX idx_agent_runtime_sessions_retain_due
    ON agent_runtime_sessions(
        CASE WHEN json_valid(meta) THEN json_extract(meta, '$.retain_until') END
    )
    WHERE closed = 1
      AND json_valid(meta)
      AND json_extract(meta, '$.retain_until') IS NOT NULL;
