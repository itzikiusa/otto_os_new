package state

import (
	"context"
	"database/sql"
	"testing"
)

func TestChannelBindings197IsEmptyAdditiveAndRollbackCompatible(t *testing.T) {
	d, p := historical(t, 196)
	d.Close()
	s, e := Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM channel_conversation_bindings") != 0 {
		t.Fatal("new table was seeded")
	}
	if _, e = s.Writer.Exec("INSERT INTO channel_conversation_bindings(workspace_id,channel,chat,has_thread,thread,session_id,updated_at) VALUES('w','slack','C',0,'','deleted-session','now')"); e != nil {
		t.Fatal(e)
	}
	s.Close()
	ms, e := migrations()
	if e != nil {
		t.Fatal(e)
	}
	var previous []migration
	for _, m := range ms {
		if m.version <= 196 {
			previous = append(previous, m)
		}
	}
	if len(previous) != 195 {
		t.Fatal("old registry changed", len(previous))
	}
	old, e := sql.Open("otto_state_sqlite3", dsn(p, false))
	if e != nil {
		t.Fatal(e)
	}
	defer old.Close()
	if e = bootstrapWithMigrations(context.Background(), old, p, previous); e != nil {
		t.Fatal("previous build rejected additive table", e)
	}
	if scalar(t, old, "SELECT count(*) FROM channel_conversation_bindings WHERE session_id='deleted-session'") != 1 {
		t.Fatal("rollback lost deleted-session authority")
	}
	if _, e = old.Exec("INSERT INTO settings(key,value_json) VALUES('channel-rollback-probe','true')"); e != nil {
		t.Fatal("old writer rejected", e)
	}
	old.Close()
	s, e = Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if scalar(t, s.Reader, "SELECT count(*) FROM channel_conversation_bindings WHERE session_id='deleted-session'") != 1 {
		t.Fatal("reopen lost authority")
	}
}
