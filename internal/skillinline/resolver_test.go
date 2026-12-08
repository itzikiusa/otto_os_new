package skillinline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/contextengine"
)

func put(t *testing.T, path, body string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
}

func TestResolverActualLibraryBundlesAndPrivateGlobalOrder(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	library := contextengine.NewLibrary(root)
	resolver, err := New(library, home)
	if err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(home, ".claude", "skills", "db-redis", "SKILL.md")
	put(t, global, "global")
	bundled := resolver.Resolve("db-redis")
	if !strings.Contains(bundled, "Redis") || bundled == "global" {
		t.Fatal("actual product body not selected")
	}
	put(t, filepath.Join(root, "skills", "db-redis", "SKILL.md"), "installed")
	put(t, filepath.Join(root, "skills", "db-redis", "references", "z.md"), "last")
	put(t, filepath.Join(root, "skills", "db-redis", "references", "a.md"), "first")
	put(t, filepath.Join(root, "skills", "db-redis", "references", "ignored.MD"), "ignore")
	put(t, filepath.Join(root, "skills", "db-redis", "references", "nested", "b.md"), "ignore")
	if got := resolver.Resolve("db-redis"); got != "installed\n\n---\n\n# Reference: a.md\n\nfirst\n\n---\n\n# Reference: z.md\n\nlast" {
		t.Fatal(got)
	}
	if got := resolver.Resolve("security-review"); !strings.Contains(got, "security") {
		t.Fatal("actual general bundle absent")
	}
	put(t, filepath.Join(home, ".claude", "skills", "private-skill", "SKILL.md"), "private body")
	put(t, filepath.Join(home, ".claude", "skills", "private-skill", "references", "a.md"), "not inlined")
	if got := resolver.Resolve("private-skill"); got != "private body" {
		t.Fatal(got)
	}
	for _, name := range []string{"", ".", "..", "../private-skill", "a/b", "a\\b", "a\x00b", "missing"} {
		if got := resolver.Resolve(name); got != "" {
			t.Fatal(name, got)
		}
	}
	if got := Compose("", "base"); got != "base" {
		t.Fatal(got)
	}
	if got := Compose("skill", "base"); got != "skill\n\n---\n\nbase" {
		t.Fatal(got)
	}
}
