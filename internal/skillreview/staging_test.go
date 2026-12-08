package skillreview

import (
	"errors"
	"os"
	"otto/internal/contextengine"
	"otto/internal/core"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
}
func messy(t *testing.T, p string) {
	for _, f := range []string{"SKILL.md", "scripts/run.py", ".mcp.json", ".env", ".env.local", "scripts/.env.production", ".git/config", "node_modules/x/index.js", "scripts/__pycache__/run.pyc", ".DS_Store"} {
		write(t, filepath.Join(p, f), "privatefixture")
	}
}
func listing(t *testing.T, root string) []string {
	t.Helper()
	out := []string{}
	e := filepath.WalkDir(root, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if p != root {
			rel, e := filepath.Rel(root, p)
			if e != nil {
				return e
			}
			out = append(out, rel)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	sort.Strings(out)
	return out
}
func TestSourceIgnoredEntriesCoverEnvVariantsButNotLookalikes(t *testing.T) {
	for _, s := range []string{".env", ".env.local", ".env.production", ".mcp.json", ".git", "node_modules", "__pycache__", ".DS_Store"} {
		if !isIgnored(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"env", ".envrc", "my.env", "SKILL.md", ".mcp.json.example", "scripts"} {
		if isIgnored(s) {
			t.Fatal(s)
		}
	}
}
func TestSourceCopySkillTreeStripsLocalArtifactsAtEveryDepth(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "s")
	messy(t, src)
	if e := copySkillTree(src, dst); e != nil {
		t.Fatal(e)
	}
	if got := listing(t, dst); !reflect.DeepEqual(got, []string{"SKILL.md", "scripts", "scripts/run.py"}) {
		t.Fatal(got)
	}
}
func TestSourceCopySkillTreeSkipsSymlinks(t *testing.T) {
	outside := t.TempDir()
	write(t, filepath.Join(outside, "secret.txt"), "outside package")
	src := t.TempDir()
	write(t, filepath.Join(src, "SKILL.md"), "x")
	if e := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(src, "link.txt")); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, filepath.Join(src, "linkdir")); e != nil {
		t.Fatal(e)
	}
	dst := filepath.Join(t.TempDir(), "s")
	if e := copySkillTree(src, dst); e != nil {
		t.Fatal(e)
	}
	if got := listing(t, dst); !reflect.DeepEqual(got, []string{"SKILL.md"}) {
		t.Fatal(got)
	}
}
func TestSourcePruneIgnoredStripsStagedTreeInPlace(t *testing.T) {
	dir := t.TempDir()
	messy(t, dir)
	pruneIgnored(dir)
	if got := listing(t, dir); !reflect.DeepEqual(got, []string{"SKILL.md", "scripts", "scripts/run.py"}) {
		t.Fatal(got)
	}
}
func TestSourcePruneIgnoredNeverReachesThroughSymlinkedDir(t *testing.T) {
	outside := t.TempDir()
	write(t, filepath.Join(outside, ".env"), "keep me")
	write(t, filepath.Join(outside, ".mcp.json"), "keep me")
	dir := t.TempDir()
	write(t, filepath.Join(dir, "SKILL.md"), "x")
	for _, n := range []string{"vendor", "node_modules"} {
		if e := os.Symlink(outside, filepath.Join(dir, n)); e != nil {
			t.Fatal(e)
		}
	}
	pruneIgnored(dir)
	for _, n := range []string{".env", ".mcp.json"} {
		if _, e := os.Stat(filepath.Join(outside, n)); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := os.Lstat(filepath.Join(dir, "node_modules")); !os.IsNotExist(e) {
		t.Fatal("ignored link retained", e)
	}
}
func TestSourceRealSkillDirRejectsTraversalBundledAndResolvesLibrary(t *testing.T) {
	lib := contextengine.NewLibrary(t.TempDir())
	dir, ok := lib.SkillDir("good")
	if !ok {
		t.Fatal("safe library name")
	}
	write(t, filepath.Join(dir, "SKILL.md"), "x")
	p := PackageRoots{Library: lib, TempDir: t.TempDir()}
	for _, bad := range []string{"../good", "..", ".", "", "a/b", "a\\b", "x\x00y"} {
		for _, source := range []string{"library", "claude", "codex", "bundled"} {
			_, e := p.EditableDir(bad, source)
			var domain core.Error
			if !errors.As(e, &domain) || domain.Kind != core.Invalid {
				t.Fatal(source, bad, e)
			}
		}
	}
	_, e := p.EditableDir("good", "bundled")
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Invalid {
		t.Fatal(e)
	}
	_, e = p.EditableDir("missing", "library")
	if !errors.As(e, &domain) || domain.Kind != core.NotFound {
		t.Fatal(e)
	}
	got, e := p.EditableDir("good", "library")
	if e != nil || got != dir || !strings.HasPrefix(got, lib.Root) {
		t.Fatal(got, e)
	}
}
func TestSourceStageTargetCopiesLibraryWithoutSecrets(t *testing.T) {
	lib := contextengine.NewLibrary(t.TempDir())
	dir, _ := lib.SkillDir("messy")
	messy(t, dir)
	p := PackageRoots{Library: lib, TempDir: t.TempDir()}
	staged, e := p.Stage("messy", "library")
	if e != nil {
		t.Fatal(e)
	}
	defer staged.Close()
	if strings.HasPrefix(staged.Path, lib.Root) {
		t.Fatal("runs on original")
	}
	if got := listing(t, staged.Path); !reflect.DeepEqual(got, []string{"SKILL.md", "scripts", "scripts/run.py"}) {
		t.Fatal(got)
	}
	if _, e = os.Stat(filepath.Join(dir, ".mcp.json")); e != nil {
		t.Fatal("original local files removed", e)
	}
	if _, e = p.Stage("../messy", "library"); e == nil {
		t.Fatal("unsafe stage")
	}
}
