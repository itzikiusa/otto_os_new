package filesystemhttp

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"otto/internal/identity"
	"otto/internal/secretpaths"
)

func TestAuthorizeLocalGoDebugSourceBoundsFilesAndImports(t *testing.T) {
	root := t.TempDir()
	user := identity.User{ID: "owner", IsRoot: true}
	h := &handler{o: Options{Home: func() (string, bool) { return filepath.Join(root, "home"), true },
		IDEProject: func(context.Context, identity.User, string, *secretpaths.ProtectedSet, bool) error { return nil }}}
	ctx := context.Background()
	source := filepath.Join(root, "main.go")
	pure := "package main\nimport \"fmt\"\nfunc main() {fmt.Println(40)}\n"
	if err := os.WriteFile(source, []byte(pure), 0600); err != nil {
		t.Fatal(err)
	}
	grant, err := h.AuthorizeLocalDebug(ctx, user, root, "main.go", "", []string{"main.go"})
	if err != nil || !grant.GoSource || !slices.Equal(grant.GoImports, []string{"fmt"}) {
		t.Fatalf("bad source grant: %+v, %v", grant, err)
	}
	additional := filepath.Join(root, "extra.go")
	if err := os.WriteFile(additional, []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.AuthorizeLocalDebug(ctx, user, root, "main.go", "", nil); err == nil {
		t.Fatal("accepted a directory needing package mode")
	}
	if err := os.Remove(additional); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("package main\nimport \"../foreign\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := grant.Recheck(ctx); err == nil {
		t.Fatal("accepted changed source bytes")
	}
	if _, err := h.AuthorizeLocalDebug(ctx, user, root, "main.go", "", nil); err == nil {
		t.Fatal("accepted project-relative import")
	}
}
