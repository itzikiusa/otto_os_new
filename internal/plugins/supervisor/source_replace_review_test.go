package supervisor

import (
	"context"
	"database/sql"
	"io"
	"os"
	"otto/internal/plugins/protocol"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSourcePluginReplaceReapsDisablesExecAndBothTokens(t *testing.T) {
	ctx := context.Background()
	db, e := sql.Open("sqlite3", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, e = db.Exec(`CREATE TABLE plugins(slug TEXT PRIMARY KEY,name TEXT NOT NULL,icon TEXT NOT NULL,version TEXT NOT NULL,description TEXT NOT NULL,source TEXT NOT NULL,exec_json TEXT NOT NULL,ui_dir TEXT,health TEXT NOT NULL,enabled INTEGER NOT NULL DEFAULT 0,token TEXT NOT NULL,installed_at TEXT NOT NULL)`)
	if e != nil {
		t.Fatal(e)
	}
	repo := NewSQLiteRegistry(db, db)
	dir := t.TempDir()
	_, e = repo.Upsert(ctx, protocol.Record{Slug: "fixture", Name: "Fixture", Source: dir, Exec: []string{"old"}, Token: "old", InstalledAt: "first"})
	if e != nil {
		t.Fatal(e)
	}
	l := &launchFixture{}
	m, e := New(Config{PluginsHome: filepath.Join(dir, "plugins"), DataDir: dir, HostAPI: "http://127.0.0.1:1"}, repo, Dependencies{Launcher: l, Probe: healthy, AllocatePort: func() (int, error) { return 41000, nil }, NewToken: func() string { return "new" }, Stdout: io.Discard, Stderr: io.Discard})
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	if _, e = m.Enable(ctx, "fixture"); e != nil {
		t.Fatal(e)
	}
	source := t.TempDir()
	if e = os.WriteFile(filepath.Join(source, "otto-plugin.json"), []byte(`{"slug":"fixture","name":"Fixture","exec":["/missing/new-executable"]}`), 0600); e != nil {
		t.Fatal(e)
	}
	updated, e := m.Install(ctx, source)
	if e != nil {
		t.Fatal(e)
	}
	if updated.Enabled {
		t.Fatal("replacement enabled")
	}
	if !reflect.DeepEqual(updated.Exec, []string{"/missing/new-executable"}) {
		t.Fatalf("exec=%q", updated.Exec)
	}
	if _, ok := m.Port("fixture"); ok {
		t.Fatal("old port retained")
	}
	for _, token := range []string{"old", "new"} {
		found, e := repo.FindEnabledByToken(ctx, token)
		if e != nil || found != nil {
			t.Fatalf("enabled token %q: %v %v", token, found, e)
		}
	}
	select {
	case <-l.children[0].waited:
	default:
		t.Fatal("old launcher lease not joined")
	}
}
