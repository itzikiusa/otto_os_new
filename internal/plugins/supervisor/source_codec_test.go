package supervisor

import (
	"context"
	"database/sql"
	"os"
	"otto/internal/plugins/protocol"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginManifestUTF8ReadToStringBoundary(t *testing.T) {
	dir := t.TempDir()
	raw := []byte("{\"slug\":\"a\",\"name\":\"\xff\",\"exec\":[\"x\"]}")
	if e := os.WriteFile(filepath.Join(dir, "otto-plugin.json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := loadManifest(dir); e == nil || !strings.Contains(e.Error(), "valid UTF-8") {
		t.Fatalf("source read_to_string UTF8 failure missing: %v", e)
	}
}
func TestSQLiteRegistrySourceStringUnicode(t *testing.T) {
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
	if _, e = repo.Upsert(context.Background(), protocol.Record{Slug: "a", Exec: []string{"x"}}); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{`["\ud800"]`, `["x",null]`, "[\"\xff\"]"} {
		if _, e = db.Exec("UPDATE plugins SET exec_json=? WHERE slug='a'", raw); e != nil {
			t.Fatal(e)
		}
		if _, e = repo.Get(context.Background(), "a"); e == nil {
			t.Errorf("source Vec<String> accepted malformed persisted argv %q", raw)
		}
	}
}
