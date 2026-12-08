package filesystemhttp

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/identity"
	"otto/internal/secretpaths"
)

func TestAuthorizeLocalDebugPinsRootedFilesAndRejectsEscapes(t *testing.T) {
	fixture := t.TempDir()
	root := filepath.Join(fixture, "project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "bin")
	source := filepath.Join(root, "main.go")
	other := filepath.Join(fixture, "outside.go")
	for name, text := range map[string]string{exe: "prebuilt fixture", source: "package main", other: "outside"} {
		if err := os.WriteFile(name, []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(other, filepath.Join(root, "escape.go")); err != nil {
		t.Fatal(err)
	}
	h := &handler{o: Options{Home: func() (string, bool) { return filepath.Join(fixture, "home"), true },
		IDEProject: func(context.Context, identity.User, string, *secretpaths.ProtectedSet, bool) error { return nil }}}
	ctx := context.Background()
	owner := identity.User{ID: "root", IsRoot: true}
	if _, err := h.AuthorizeLocalDebug(ctx, owner, root, "bin", "", []string{"escape.go"}); err == nil {
		t.Fatal("authorized a breakpoint symlink outside the target")
	}
	if _, err := h.AuthorizeLocalDebug(ctx, identity.User{ID: "viewer"}, root, "bin", "", nil); err == nil {
		t.Fatal("authorized debug for a viewer")
	}
	grant, err := h.AuthorizeLocalDebug(ctx, owner, root, "bin", ".", []string{"main.go"})
	if err != nil {
		t.Fatal(err)
	}
	project, err := canonicalIDE(root)
	if err != nil {
		t.Fatal(err)
	}
	if grant.Root != project || grant.CWD != project || grant.Program != filepath.Join(project, "bin") ||
		len(grant.BreakpointPaths) != 1 || grant.BreakpointPaths[0] != filepath.Join(project, "main.go") {
		t.Fatalf("incorrect canonical grant: %+v", grant)
	}
	replacement := filepath.Join(root, "replacement")
	if err := os.WriteFile(replacement, []byte("different executable"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, exe); err != nil {
		t.Fatal(err)
	}
	if err := grant.Recheck(ctx); err == nil {
		t.Fatal("accepted executable inode replacement")
	}
}
