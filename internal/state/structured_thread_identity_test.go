package state

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/mattn/go-sqlite3"
)

// Exercise the predecessor's persisted pre-launch row shape through ordinary
// Go state boot and reopen. There is no HTTP create or provider in this test.
func TestFreshStructuredThreadInitialIdentitySurvivesReopen(t *testing.T) {
	ctx := context.Background()
	store, path := openTest(t)
	const stamp = "2026-12-06T00:00:00Z"
	if _, err := store.Writer.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,display_name,created_at) VALUES
		 ('owner','owner','disabled','Owner',?), ('other','other','disabled','Other',?)`, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Writer.ExecContext(ctx, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES
		 ('workspace','Workspace','/fixture/workspace',?), ('other-workspace','Other','/fixture/other',?)`, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	const id = "01KBGZ3G00D3PTZW1BGHW9WM4D"
	const insert = `INSERT INTO agent_runtime_sessions
		(id,workspace_id,provider,title,cwd,model,access_mode,created_by,created_at,last_active_at,parent_id,meta)
		VALUES (?,?,'codex','Saved thread','/fixture/workspace','fixture-model','approval-required',?,?,?,NULL,?)`
	const metadata = `{"origin":{"id":"fixture-origin","kind":"connection"},"source":"connection-diagnose"}`
	if _, err := store.Writer.ExecContext(ctx, insert, id, "workspace", "owner", stamp, stamp, metadata); err != nil {
		t.Fatal(err)
	}
	_, err := store.Writer.ExecContext(ctx, insert, id, "other-workspace", "other", stamp, stamp, nil)
	var sqliteErr sqlite3.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.ExtendedCode != sqlite3.ErrConstraintPrimaryKey {
		t.Fatalf("duplicate Otto id did not fail with the original primary key: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var owner, workspace, provider, title, cwd, model, accessMode, meta, created, active string
	var native, parent, effort sql.NullString
	var last, reserved, closed, titleAuto int64
	if err := reopened.Reader.QueryRowContext(ctx, `SELECT created_by,workspace_id,provider,title,cwd,model,access_mode,meta,
		created_at,last_active_at,native_thread_id,parent_id,effort,last_seq,seq_reserved,closed,title_auto
		FROM agent_runtime_sessions WHERE id=?`, id).Scan(&owner, &workspace, &provider, &title, &cwd, &model,
		&accessMode, &meta, &created, &active, &native, &parent, &effort, &last, &reserved, &closed, &titleAuto); err != nil {
		t.Fatal(err)
	}
	if owner != "owner" || workspace != "workspace" || provider != "codex" || title != "Saved thread" ||
		cwd != "/fixture/workspace" || model != "fixture-model" || accessMode != "approval-required" ||
		meta != metadata || created != stamp || active != stamp {
		t.Fatal("reopen changed the predecessor-shaped structured identity or options")
	}
	if native.Valid || parent.Valid || effort.Valid || last != 0 || reserved != 0 || closed != 0 || titleAuto != 0 ||
		scalar(t, reopened.Reader, "SELECT count(*) FROM agent_runtime_entities") != 0 ||
		scalar(t, reopened.Reader, "SELECT count(*) FROM sessions") != 0 {
		t.Fatal("persisting an initial row invented provider, projection or terminal state")
	}
}
