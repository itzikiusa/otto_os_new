package state

import (
	"context"
	"database/sql"
	"testing"
)

func TestNativeNotice199EmptyAndPreviousBuildKeepsOriginalTuple(t *testing.T) {
	d, path := historical(t, 198)
	for _, q := range []string{
		`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('notice-user','notice-user','x','Owner',0,'now')`,
		`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('notice-ws','Native','/private/tmp/native','now')`,
		`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('notice-session','notice-ws','agent','codex','Native','idle','/private/tmp/native','notice-user','now','now')`,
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
	if scalar(t, s.Reader, `SELECT count(*) FROM session_native_notices`) != 0 {
		t.Fatal("notice migration seeded attention")
	}
	if _, e = s.Writer.Exec(`INSERT INTO session_native_notices(session_id,notice_id,thread_id,turn_id,kind,epoch,revision) VALUES('notice-session','original-id','actual-thread','actual-turn','turn_end',42,7)`); e != nil {
		t.Fatal(e)
	}
	s.Close()
	ms, e := migrations()
	if e != nil {
		t.Fatal(e)
	}
	var previous []migration
	for _, m := range ms {
		if m.version <= 198 {
			previous = append(previous, m)
		}
	}
	if len(previous) != 197 {
		t.Fatal("previous native198 registry changed", len(previous))
	}
	old, e := sql.Open("otto_state_sqlite3", dsn(path, false))
	if e != nil {
		t.Fatal(e)
	}
	defer old.Close()
	if e = bootstrapWithMigrations(context.Background(), old, path, previous); e != nil {
		t.Fatal("previous binary rejected additive notice schema", e)
	}
	if _, e = old.Exec(`UPDATE sessions SET title='old writer' WHERE id='notice-session'`); e != nil {
		t.Fatal(e)
	}
	if scalar(t, old, `SELECT count(*) FROM session_native_notices WHERE notice_id='original-id' AND epoch=42 AND revision=7 AND state='pending'`) != 1 {
		t.Fatal("old writer changed original notice tuple")
	}
	if _, e = old.Exec(`DELETE FROM sessions WHERE id='notice-session'`); e != nil {
		t.Fatal(e)
	}
	if scalar(t, old, `SELECT count(*) FROM session_native_notices`) != 0 {
		t.Fatal("session deletion orphaned notice")
	}
}
