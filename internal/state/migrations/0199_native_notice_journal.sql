-- Immutable native notice identity/order. Empty on upgrade; no process,
-- permission grant, answer value, prompt body or retry queue is stored here.
CREATE TABLE session_native_notices (
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    notice_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    turn_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK(kind IN ('turn_end','approval','question')),
    logical_key TEXT NOT NULL DEFAULT '',
    epoch INTEGER NOT NULL CHECK(epoch > 0),
    revision INTEGER NOT NULL CHECK(revision >= 0),
    state TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','published','historical')),
    PRIMARY KEY(session_id,notice_id)
);
