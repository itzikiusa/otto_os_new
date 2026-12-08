package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"otto/internal/usage/model"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func event() model.Event {
	ts := "2026-10-18T01:00:00Z"
	return model.Event{TS: &ts, InputTokens: 1000, SessionID: "session", WorkspaceID: "workspace", Provider: "codex", Kind: "completion"}
}
func decoded(t *testing.T, b json.RawMessage) any {
	t.Helper()
	var v any
	if e := json.Unmarshal(b, &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestCheckpointFlattenSourcePathsAndChangedChunks(t *testing.T) {
	raw := json.RawMessage(`{"cursors":{"/tmp/a~b/\"c":123},"seen":{"chunks":{"0":["a","b"],"1":["c"]}},"held":{},"order":[]}`)
	parts, e := flatten(raw)
	if e != nil {
		t.Fatal(e)
	}
	out, e := inflate(parts)
	if e != nil || !reflect.DeepEqual(decoded(t, raw), decoded(t, out)) {
		t.Fatal(string(out), e)
	}
	next, e := flatten(bytes.Replace(raw, []byte(`["c"]`), []byte(`["c","d"]`), 1))
	if e != nil {
		t.Fatal(e)
	}
	n := 0
	for k, v := range next {
		if parts[k] != v {
			n++
		}
	}
	if n != 1 {
		t.Fatal(n)
	}
}
func TestCheckpointAndOriginalIDsSurviveCrashBoundaries(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "journal.sqlite3")
	j, e := Open(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	if c, e := j.Checkpoint(ctx); c != nil || e != nil {
		t.Fatal(string(c), e)
	}
	if e = j.Commit(ctx, json.RawMessage(`{"offset":123}`), []model.Event{event()}); e != nil {
		t.Fatal(e)
	}
	before, e := j.Pending(ctx, 100)
	if e != nil || len(before) != 1 || len(before[0].EventID) != 26 {
		t.Fatal(before, e)
	}
	j.Close()
	j, e = Open(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	defer j.Close()
	replay, e := j.Pending(ctx, 100)
	if e != nil || len(replay) != 1 || replay[0].EventID != before[0].EventID || replay[0].Event.InputTokens != 1000 {
		t.Fatal(replay, e)
	}
	c, e := j.Checkpoint(ctx)
	if e != nil || string(c) != `{"offset":123}` {
		t.Fatal(string(c), e)
	}
	if e = j.Ack(ctx, replay); e != nil {
		t.Fatal(e)
	}
	n, e := j.PendingCount(ctx)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
	c, e = j.Checkpoint(ctx)
	if e != nil || string(c) != `{"offset":123}` {
		t.Fatal(string(c), e)
	}
}
func TestFailedOutboxWriteCannotAdvanceCheckpoint(t *testing.T) {
	ctx := context.Background()
	j, e := Open(ctx, filepath.Join(t.TempDir(), "journal.sqlite3"))
	if e != nil {
		t.Fatal(e)
	}
	defer j.Close()
	if e = j.Commit(ctx, []byte(`{"offset":0}`), nil); e != nil {
		t.Fatal(e)
	}
	if _, e = j.db.ExecContext(ctx, "CREATE TRIGGER fail_outbox BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT, 'simulated disk full'); END"); e != nil {
		t.Fatal(e)
	}
	if e = j.Commit(ctx, []byte(`{"offset":123}`), []model.Event{event()}); e == nil {
		t.Fatal("failed write hidden")
	}
	c, e := j.Checkpoint(ctx)
	if e != nil || string(c) != `{"offset":0}` {
		t.Fatal(string(c), e)
	}
	n, e := j.PendingCount(ctx)
	if n != 0 || e != nil {
		t.Fatal(n, e)
	}
}
func TestCorruptJournalNeverReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.sqlite3")
	original := []byte("not a SQLite database")
	if e := os.WriteFile(path, original, 0600); e != nil {
		t.Fatal(e)
	}
	if j, e := Open(context.Background(), path); e == nil {
		j.Close()
		t.Fatal("corruption accepted")
	}
	after, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(after, original) {
		t.Fatal("corrupt evidence changed", after, e)
	}
}
func TestCheckpointRemovesObsoletePartsAndRejectsMalformedPayload(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "journal.sqlite3")
	j, e := Open(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	if e = j.Commit(ctx, []byte(`{"old":{"key":1},"kept":[1]}`), nil); e != nil {
		t.Fatal(e)
	}
	if e = j.Commit(ctx, []byte(`{"kept":[2]}`), nil); e != nil {
		t.Fatal(e)
	}
	j.Close()
	j, e = Open(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	c, e := j.Checkpoint(ctx)
	if e != nil || string(c) != `{"kept":[2]}` {
		t.Fatal(string(c), e)
	}
	if _, e = j.db.ExecContext(ctx, "UPDATE checkpoint_parts SET payload='invalid JSON'"); e != nil {
		t.Fatal(e)
	}
	j.Close()
	j, e = Open(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	defer j.Close()
	if _, e = j.Checkpoint(ctx); e == nil {
		t.Fatal("malformed payload became empty checkpoint")
	}
}
func TestJournalWALFullAndBackpressure(t *testing.T) {
	ctx := context.Background()
	j, e := Open(ctx, filepath.Join(t.TempDir(), "journal.sqlite3"))
	if e != nil {
		t.Fatal(e)
	}
	defer j.Close()
	var mode string
	var sync int
	if e = j.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); e != nil || mode != "wal" {
		t.Fatal(mode, e)
	}
	if e = j.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&sync); e != nil || sync != 2 {
		t.Fatal(sync, e)
	}
	if j.db.Stats().MaxOpenConnections != 1 {
		t.Fatal(j.db.Stats())
	}
	if e = j.Commit(ctx, []byte(`{"offset":0}`), nil); e != nil {
		t.Fatal(e)
	}
	if _, e = j.db.ExecContext(ctx, `WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<100000) INSERT INTO outbox(event_id,payload) SELECT CAST(x AS TEXT),'{}' FROM n`); e != nil {
		t.Fatal(e)
	}
	if e = j.Commit(ctx, []byte(`{"offset":1}`), []model.Event{event()}); e == nil || !strings.Contains(e.Error(), "usage outbox full; source checkpoint retained") {
		t.Fatal(e)
	}
	c, e := j.Checkpoint(ctx)
	if e != nil || string(c) != `{"offset":0}` {
		t.Fatal(string(c), e)
	}
}

func TestAckIsAtomicAndCheckpointTouchesOnlyChangedLeaf(t *testing.T) {
	ctx := context.Background()
	j, e := Open(ctx, filepath.Join(t.TempDir(), "journal.sqlite3"))
	if e != nil {
		t.Fatal(e)
	}
	defer j.Close()
	if e = j.Commit(ctx, []byte(`{"stable":[1],"changed":[1]}`), []model.Event{event(), event()}); e != nil {
		t.Fatal(e)
	}
	if _, e = j.db.ExecContext(ctx, `CREATE TABLE writes(n INTEGER); CREATE TRIGGER track_parts AFTER UPDATE ON checkpoint_parts BEGIN INSERT INTO writes(n) VALUES(1); END`); e != nil {
		t.Fatal(e)
	}
	if e = j.Commit(ctx, []byte(`{"stable":[1],"changed":[2]}`), nil); e != nil {
		t.Fatal(e)
	}
	var writes int
	if e = j.db.QueryRowContext(ctx, "SELECT count(*) FROM writes").Scan(&writes); e != nil || writes != 1 {
		t.Fatal(writes, e)
	}
	rows, e := j.Pending(ctx, 100)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = j.db.ExecContext(ctx, `CREATE TRIGGER fail_ack BEFORE DELETE ON outbox WHEN OLD.event_id='`+rows[1].EventID+`' BEGIN SELECT RAISE(ABORT,'simulated acknowledgement failure'); END`); e != nil {
		t.Fatal(e)
	}
	if e = j.Ack(ctx, rows); e == nil {
		t.Fatal("ack failure hidden")
	}
	pending, e := j.Pending(ctx, 100)
	if e != nil || len(pending) != 2 || pending[0].EventID != rows[0].EventID || pending[1].EventID != rows[1].EventID {
		t.Fatal(pending, e)
	}
}
