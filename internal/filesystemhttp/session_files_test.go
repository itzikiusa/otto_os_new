package filesystemhttp

import (
	"context"
	"os"
	"otto/internal/secretpaths"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionFilesSourceBoundariesAndRelativeBrowse(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "cwd")
	outside := filepath.Join(root, "outside")
	for _, p := range []string{cwd, outside, filepath.Join(cwd, "src/.git")} {
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	os.WriteFile(filepath.Join(cwd, "src/main.go"), []byte("package main"), 0600)
	os.WriteFile(filepath.Join(outside, "secret"), []byte("kept"), 0600)
	os.Symlink(outside, filepath.Join(cwd, "escape"))
	s := NewSessionFiles(filepath.Join(root, "data"), secretpaths.NewProtectedSet(secretpaths.Env{Home: root, DataDir: filepath.Join(root, "data")}))
	for _, rel := range []string{"/etc/passwd", "../outside/secret", "escape/secret"} {
		if _, e := s.Read(context.Background(), cwd, rel, false); e == nil {
			t.Fatal("escape accepted", rel)
		}
	}
	b, e := s.Browse(context.Background(), cwd, "", false)
	if e != nil || b.Path != "" || b.Parent != nil || len(b.Entries) != 1 || b.Entries[0].Path != "src" || !b.Entries[0].IsGitRepo {
		t.Fatal(b, e)
	}
	b, e = s.Browse(context.Background(), cwd, "src", false)
	if e != nil || b.Path != "src" || b.Parent == nil || *b.Parent != "" || b.Entries[len(b.Entries)-1].Path != "src/main.go" {
		t.Fatal(b, e)
	}
	r, e := s.Read(context.Background(), cwd, "src/main.go", false)
	if e != nil || r.Path != "src/main.go" || r.Language != "go" || r.Content != "package main" || r.Truncated {
		t.Fatal(r, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = s.Browse(ctx, cwd, "", false); e == nil {
		t.Fatal("canceled browse accepted")
	}
}
func TestSessionFilesSourceAgentAreaAndStateDeny(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	cwd := filepath.Join(data, "workflow-runs", "run")
	os.MkdirAll(cwd, 0700)
	os.WriteFile(filepath.Join(cwd, "notes.md"), []byte("hello"), 0600)
	os.WriteFile(filepath.Join(cwd, "otto.db-wal"), []byte("state"), 0600)
	s := NewSessionFiles(data, secretpaths.NewProtectedSet(secretpaths.Env{Home: root, DataDir: data}))
	if _, e := s.Read(context.Background(), cwd, "notes.md", true); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Read(context.Background(), cwd, "otto.db-wal", true); e == nil {
		t.Fatal("state leaked")
	}
	if _, e := s.Read(context.Background(), data, "workflow-runs/run/notes.md", true); e == nil {
		t.Fatal("whole area opened")
	}
	os.WriteFile(filepath.Join(cwd, "binary"), []byte{0, 1}, 0600)
	r, e := s.Read(context.Background(), cwd, "binary", true)
	if e != nil || r.Content != "" || !r.Truncated {
		t.Fatal(r, e)
	}
	os.WriteFile(filepath.Join(cwd, "large"), []byte(strings.Repeat("é", 300000)), 0600)
	r, e = s.Read(context.Background(), cwd, "large", true)
	if e != nil || !r.Truncated || len(r.Content) > 400*1024 {
		t.Fatal(len(r.Content), r.Truncated, e)
	}
}
