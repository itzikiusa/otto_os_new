package archive

import (
	"context"
	"encoding/base64"
	"os"
	"otto/internal/state"
	"otto/internal/vault"
	"path/filepath"
	"strings"
	"testing"
)

func engine(t *testing.T, s *state.Store) (*Engine, string) {
	t.Helper()
	dir := t.TempDir()
	home := t.TempDir()
	v, e := vault.New(context.Background(), s, vault.Options{Home: &home, DisableWatch: true})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { v.Close() })
	a, e := New(Options{Lifecycle: context.Background(), Store: s, DataDir: dir, Version: "test", Vault: v})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { a.Close() })
	return a, dir
}
func seedSource(t *testing.T, s *state.Store) {
	t.Helper()
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,is_root,created_at) VALUES('old-user','same-name','do-not-export',1,'now')`, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Test','/external/repo','now')`, `INSERT INTO workspace_members VALUES('ws','old-user','admin')`, `INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('session','ws','agent','codex','Session','running','/external/repo','old-user','now','now')`, `INSERT INTO vaults(id,ws_id,name,root_path,created_at) VALUES(300,'ws','Docs','/old/vault','now')`, `INSERT INTO canvas_scenes(id,workspace_id,title,doc_json,created_by,created_at,updated_at) VALUES('scene','ws','Scene','{}','old-user','now','now')`, `INSERT INTO scheduled_tasks(id,workspace_id,name,enabled,created_at,updated_at) VALUES('schedule','ws','Schedule',1,'now','now')`, `INSERT INTO workflows(id,workspace_id,name,created_by,created_at,updated_at) VALUES('workflow','ws','Workflow','old-user','now','now')`, `INSERT INTO workflow_runs(id,workflow_id,workspace_id,status,started_at) VALUES('run','workflow','ws','running','now')`, `INSERT INTO swarms(id,workspace_id,name,status,created_by,created_at,updated_at) VALUES('swarm','ws','Swarm','active','old-user','now','now')`, `INSERT INTO goal_loops(id,workspace_id,name,repo_path,definition_json,limits_json,config_json,status,created_by,created_at,updated_at) VALUES('loop','ws','Loop','/external/repo','{}','{}','{}','running','old-user','now','now')`, `INSERT INTO goal_loop_iterations(id,loop_id,workspace_id,idx,status,started_at) VALUES('iteration','loop','ws',1,'executing','now')`} {
		if _, e := s.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
}
func TestSourceCrossProfileRowsRestoreWithRealConstraintsAndInertRuntime(t *testing.T) {
	ctx := context.Background()
	source := pool(t)
	seedSource(t, source)
	src, _ := engine(t, source)
	a, e := src.BuildSnapshot(ctx, SnapshotOptions{IncludeFiles: false})
	if e != nil {
		t.Fatal(e)
	}
	for _, table := range []string{"workspace_members", "auth_sessions"} {
		if _, ok := a.Records[table]; ok {
			t.Fatal("exported permission/credential table")
		}
	}
	raw, e := a.MarshalJSON()
	if e != nil || strings.Contains(string(raw), "do-not-export") {
		t.Fatal("hash escaped", e)
	}
	id := "300"
	a.Roots = append(a.Roots, Root{ID: "vault-300", Kind: "vault", OwnerID: &id})
	document := []byte("# Restored\nExact user document\n")
	a.Files = append(a.Files, File{Root: "vault-300", Path: "readme.md", SHA256: digest(document), ContentBase64: base64.StdEncoding.EncodeToString(document)})
	target := pool(t)
	if _, e = target.Writer.Exec(`INSERT INTO users(id,username,password_hash,is_root,created_at) VALUES('local-user','same-name','retained',1,'now')`); e != nil {
		t.Fatal(e)
	}
	dst, dir := engine(t, target)
	p, e := dst.PreviewRestore(ctx, a, Abort)
	if e != nil || !p.CanRestore {
		t.Fatal(p, e)
	}
	r, e := dst.RestoreSnapshot(ctx, a, RestoreOptions{Abort, p.PreviewToken, true})
	if e != nil || r.RecordsInserted <= 8 {
		t.Fatal(r, e)
	}
	var createdBy, hash string
	var memberships, enabled int
	if e = target.Reader.QueryRow("SELECT created_by FROM sessions WHERE id='session'").Scan(&createdBy); e != nil || createdBy != "local-user" {
		t.Fatal(createdBy, e)
	}
	if e = target.Reader.QueryRow("SELECT password_hash FROM users WHERE id='local-user'").Scan(&hash); e != nil || hash != "retained" {
		t.Fatal(hash, e)
	}
	if e = target.Reader.QueryRow("SELECT count(*) FROM workspace_members").Scan(&memberships); e != nil || memberships != 0 {
		t.Fatal(memberships, e)
	}
	for _, v := range [][3]string{{"sessions", "session", "exited"}, {"workflow_runs", "run", "error"}, {"swarms", "swarm", "paused"}, {"goal_loops", "loop", "paused"}, {"goal_loop_iterations", "iteration", "error"}} {
		var status string
		if e = target.Reader.QueryRow("SELECT status FROM "+quote(v[0])+" WHERE id=?", v[1]).Scan(&status); e != nil || status != v[2] {
			t.Fatal(v, status, e)
		}
	}
	if e = target.Reader.QueryRow("SELECT enabled FROM scheduled_tasks WHERE id='schedule'").Scan(&enabled); e != nil || enabled != 0 {
		t.Fatal(enabled, e)
	}
	var root string
	if e = target.Reader.QueryRow("SELECT root_path FROM vaults WHERE id=300").Scan(&root); e != nil || !strings.HasPrefix(root, filepath.Join(dir, "restored")) {
		t.Fatal(root, e)
	}
	b, e := os.ReadFile(filepath.Join(root, "readme.md"))
	if e != nil || string(b) != string(document) {
		t.Fatal("document lost", e)
	}
	note, e := dst.o.Vault.(*vault.Engine).Note(ctx, "ws", 300, "readme.md")
	if e != nil || note.Raw != string(document) {
		t.Fatal("vault index not rebuilt", e)
	}
}
func TestSourcePreviewBindingIgnoresUnrelatedRowsButChangesOnImportConflict(t *testing.T) {
	ctx := context.Background()
	source := pool(t)
	if _, err := source.Writer.Exec(`INSERT INTO settings VALUES('archive-fixture','{"value":1}')`); err != nil {
		t.Fatal(err)
	}
	src, _ := engine(t, source)
	a, e := src.BuildSnapshot(ctx, SnapshotOptions{})
	if e != nil {
		t.Fatal(e)
	}
	a.Records = map[string][]Row{"settings": a.Records["settings"]}
	target := pool(t)
	dst, _ := engine(t, target)
	p, e := dst.PreviewRestore(ctx, a, Abort)
	if e != nil {
		t.Fatal(e)
	}
	if _, err := target.Writer.Exec(`INSERT INTO settings VALUES('unrelated-background-update','1')`); err != nil {
		t.Fatal(err)
	}
	same, e := dst.PreviewRestore(ctx, a, Abort)
	if e != nil || p.PreviewToken != same.PreviewToken {
		t.Fatal("unrelated write invalidated preview", e)
	}
	if _, err := target.Writer.Exec(`INSERT INTO settings VALUES('archive-fixture','2')`); err != nil {
		t.Fatal(err)
	}
	changed, e := dst.PreviewRestore(ctx, a, Abort)
	if e != nil || changed.PreviewToken == p.PreviewToken {
		t.Fatal("conflict did not invalidate preview", e)
	}
	if _, e = dst.RestoreSnapshot(ctx, a, RestoreOptions{Abort, p.PreviewToken, true}); e == nil {
		t.Fatal("stale preview accepted")
	}
	var raw string
	if err := target.Reader.QueryRow("SELECT value_json FROM settings WHERE key='archive-fixture'").Scan(&raw); err != nil || raw != "2" {
		t.Fatal("local setting overwritten", err)
	}
}
func TestSourceInvalidForeignKeysRollbackEveryInsertAndPermissionsRejected(t *testing.T) {
	ctx := context.Background()
	s := pool(t)
	a, _ := engine(t, s)
	snapshot, e := a.BuildSnapshot(ctx, SnapshotOptions{})
	if e != nil {
		t.Fatal(e)
	}
	snapshot.Records = map[string][]Row{"sessions": {row(`{"id":"bad","workspace_id":"missing","title":"bad","kind":"agent","provider":"codex","status":"running","cwd":"/tmp","created_by":"missing","created_at":"now","last_active_at":"now"}`)}}
	preview, e := a.PreviewRestore(ctx, snapshot, Abort)
	if e != nil || preview.CanRestore || preview.PreviewToken != "" {
		t.Fatal(preview, e)
	}
	var n int
	if e = s.Reader.QueryRow("SELECT count(*) FROM sessions WHERE id='bad'").Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	snapshot.Records["workspace_members"] = []Row{}
	if _, e = a.PreviewRestore(ctx, snapshot, Abort); e == nil {
		t.Fatal("permissions imported")
	}
}

func TestSourceMapMembershipPreservesEmptyExistingIdentity(t *testing.T) {
	ctx := context.Background()
	source := pool(t)
	seedSource(t, source)
	src, _ := engine(t, source)
	a, e := src.BuildSnapshot(ctx, SnapshotOptions{})
	if e != nil {
		t.Fatal(e)
	}
	target := pool(t)
	if _, e = target.Writer.Exec(`INSERT INTO users(id,username,password_hash,is_root,created_at) VALUES('','same-name','retained',1,'now')`); e != nil {
		t.Fatal(e)
	}
	dst, _ := engine(t, target)
	p, e := dst.PreviewRestore(ctx, a, Abort)
	if e != nil || !p.CanRestore {
		t.Fatal("source contains_key identity mapping must skip duplicate username", p.Conflicts, e)
	}
}
func TestSourceOptionalDefaultProfilePreservesEmptyStringID(t *testing.T) {
	ctx := context.Background()
	source := pool(t)
	if _, e := source.Writer.Exec(`UPDATE mcp_profiles SET is_default=0;INSERT INTO mcp_profiles(id,name,description,all_tools,groups_json,include_tools_json,exclude_tools_json,builtin,locked,is_default,created_at,updated_at) VALUES('','Empty ID profile','fixture',0,'[]','[]','[]',0,0,1,'now','now')`); e != nil {
		t.Fatal(e)
	}
	src, _ := engine(t, source)
	a, e := src.BuildSnapshot(ctx, SnapshotOptions{})
	if e != nil {
		t.Fatal(e)
	}
	target := pool(t)
	dst, _ := engine(t, target)
	p, e := dst.PreviewRestore(ctx, a, Abort)
	if e != nil || !p.CanRestore {
		t.Fatal(p, e)
	}
	if _, e = dst.RestoreSnapshot(ctx, a, RestoreOptions{Abort, p.PreviewToken, true}); e != nil {
		t.Fatal(e)
	}
	var id string
	if e = target.Reader.QueryRow("SELECT id FROM mcp_profiles WHERE is_default=1").Scan(&id); e != nil || id != "" {
		t.Fatal("Some(empty) default was confused with None", id, e)
	}
}
