package supervisor

import (
	"context"
	"database/sql"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"otto/internal/plugins/protocol"
)

func TestSQLiteRegistryPreservesInstallTimeAndRevokesToken(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE plugins(slug TEXT PRIMARY KEY,name TEXT NOT NULL,icon TEXT NOT NULL,version TEXT NOT NULL,description TEXT NOT NULL,source TEXT NOT NULL,exec_json TEXT NOT NULL,ui_dir TEXT,health TEXT NOT NULL,enabled INTEGER NOT NULL DEFAULT 0,token TEXT NOT NULL,installed_at TEXT NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	r := NewSQLiteRegistry(db, db)
	ctx := context.Background()
	p := protocol.Record{Slug: "fixture", Name: "Fixture", Exec: []string{"node", "server.js"}, Token: "old", InstalledAt: "first"}
	p, err = r.Upsert(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if p.Enabled {
		t.Fatal("installed enabled")
	}
	if err = r.SetEnabled(ctx, p.Slug, true); err != nil {
		t.Fatal(err)
	}
	if found, err := r.FindEnabledByToken(ctx, "old"); err != nil || found == nil {
		t.Fatalf("token missing %v", err)
	}
	p.Token = "new"
	p.InstalledAt = "second"
	p, err = r.Upsert(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if p.Enabled || p.InstalledAt != "first" {
		t.Fatal("reinstall must disable and preserve original installation time")
	}
	for _, token := range []string{"old", "new"} {
		if found, err := r.FindEnabledByToken(ctx, token); err != nil || found != nil {
			t.Fatalf("revoked token accepted %v", err)
		}
	}
	if rows, err := r.List(ctx); err != nil || len(rows) != 1 {
		t.Fatal("list failed", err)
	}
	if err = r.Delete(ctx, p.Slug); err != nil {
		t.Fatal(err)
	}
	if found, err := r.Get(ctx, p.Slug); err != nil || found != nil {
		t.Fatalf("deleted row found %v", err)
	}
}

func TestSQLiteRegistryRejectsCorruptArgv(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE plugins(slug TEXT PRIMARY KEY,name TEXT NOT NULL,icon TEXT NOT NULL,version TEXT NOT NULL,description TEXT NOT NULL,source TEXT NOT NULL,exec_json TEXT NOT NULL,ui_dir TEXT,health TEXT NOT NULL,enabled INTEGER NOT NULL DEFAULT 0,token TEXT NOT NULL,installed_at TEXT NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	r := NewSQLiteRegistry(db, db)
	ctx := context.Background()
	if _, err = r.Upsert(ctx, protocol.Record{Slug: "fixture", Exec: []string{"fixture-only"}}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`null`, `[null]`, `[123]`, `{}`} {
		if _, err = db.Exec(`UPDATE plugins SET exec_json = ? WHERE slug = 'fixture'`, raw); err != nil {
			t.Fatal(err)
		}
		if _, err = r.Get(ctx, "fixture"); err == nil {
			t.Errorf("accepted malformed persisted argv: %s", raw)
		}
	}
}
