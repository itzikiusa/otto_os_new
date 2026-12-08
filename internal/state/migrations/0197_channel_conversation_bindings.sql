-- Conversation authority must survive deletion of its referenced session.
-- This additive table is empty on migration and intentionally has no session FK.
CREATE TABLE channel_conversation_bindings (
    workspace_id TEXT NOT NULL,
    channel TEXT NOT NULL,
    chat TEXT NOT NULL,
    has_thread INTEGER NOT NULL CHECK (has_thread IN (0,1)),
    thread TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL,
    detached INTEGER NOT NULL DEFAULT 0 CHECK (detached IN (0,1)),
    needs_history INTEGER NOT NULL DEFAULT 0 CHECK (needs_history IN (0,1)),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (workspace_id, channel, chat, has_thread, thread),
    CHECK (has_thread = 1 OR thread = '')
);
