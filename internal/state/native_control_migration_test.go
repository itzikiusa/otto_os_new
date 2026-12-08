package state

import (
	"context"
	"database/sql"
	"testing"
)

func TestNativeControl198EmptyAdditiveTablesAndPreviousBuildRollback(t *testing.T) {
	d, path := historical(t, 197)
	for _, q := range []string{
		`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('native-owner','native-owner','x','Owner',0,'now')`,
		`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('native-ws','Native','/private/tmp/native','now')`,
		`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('native-session','native-ws','agent','codex','Native','running','/private/tmp/native','native-owner','now','now')`,
	} {
		if _, e := d.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	d.Close()
	s, e := Open(context.Background(), path)
	if e != nil {
		t.Fatal(e)
	}
	for _, table := range []string{"session_agent_state", "session_native_turns", "session_native_items"} {
		if scalar(t, s.Reader, "SELECT count(*) FROM "+table) != 0 {
			t.Fatal("new native table was seeded", table)
		}
	}
	if _, e = s.Writer.Exec(`INSERT INTO session_agent_state(session_id,epoch,phase,thread_id,account_id,provider_home) VALUES('native-session',42,'working','actual-thread','account-scope','/private/tmp/native-home')`); e != nil {
		t.Fatal(e)
	}
	s.Close()
	ms, e := migrations()
	if e != nil {
		t.Fatal(e)
	}
	var previous []migration
	for _, m := range ms {
		if m.version <= 197 {
			previous = append(previous, m)
		}
	}
	if len(previous) != 196 {
		t.Fatal("previous immutable registry changed", len(previous))
	}
	old, e := sql.Open("otto_state_sqlite3", dsn(path, false))
	if e != nil {
		t.Fatal(e)
	}
	if e = bootstrapWithMigrations(context.Background(), old, path, previous); e != nil {
		old.Close()
		t.Fatal("old binary rejected appended native schema", e)
	}
	if _, e = old.Exec(`UPDATE sessions SET title='old writer still works' WHERE id='native-session'`); e != nil {
		old.Close()
		t.Fatal(e)
	}
	if scalar(t, old, `SELECT count(*) FROM session_agent_state WHERE session_id='native-session' AND epoch=42 AND thread_id='actual-thread'`) != 1 {
		t.Fatal("old writer damaged new native identity/epoch")
	}
	old.Close()
	s, e = Open(context.Background(), path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if scalar(t, s.Reader, `SELECT count(*) FROM session_agent_state WHERE epoch=42`) != 1 {
		t.Fatal("reopen lost durable generation")
	}
	if _, e = s.Writer.Exec(`DELETE FROM sessions WHERE id='native-session'`); e != nil {
		t.Fatal(e)
	}
	if scalar(t, s.Reader, `SELECT count(*) FROM session_agent_state`) != 0 {
		t.Fatal("removed session retained orphan native authority")
	}
}
