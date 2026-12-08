-- Native transport state belongs to the existing Session. No credentials or
-- synthetic sessions are introduced; every new table starts empty.
CREATE TABLE session_agent_state (
    session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    epoch INTEGER NOT NULL DEFAULT 0 CHECK(epoch >= 0),
    phase TEXT NOT NULL DEFAULT 'disconnected',
    thread_id TEXT NOT NULL DEFAULT '',
    active_turn_id TEXT NOT NULL DEFAULT '',
    revision INTEGER NOT NULL DEFAULT 0,
    transcript_revision INTEGER NOT NULL DEFAULT 0,
    delivery_unknown INTEGER NOT NULL DEFAULT 0 CHECK(delivery_unknown IN (0,1)),
    account_id TEXT NOT NULL DEFAULT '',
    provider_home TEXT NOT NULL DEFAULT ''
);
CREATE TABLE session_native_turns (
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    thread_id TEXT NOT NULL,
    turn_id TEXT NOT NULL,
    status TEXT NOT NULL,
    PRIMARY KEY(session_id,thread_id,turn_id)
);
CREATE TABLE session_native_items (
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    thread_id TEXT NOT NULL,
    turn_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    body_json TEXT NOT NULL,
    complete INTEGER NOT NULL DEFAULT 0 CHECK(complete IN (0,1)),
    PRIMARY KEY(session_id,thread_id,turn_id,item_id)
);
