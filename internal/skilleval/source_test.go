package skilleval

import (
	"context"
	"os"
	"otto/internal/contextengine"
	"otto/internal/skillmodel"
	"path/filepath"
	"strings"
	"testing"
)

func sourceWrite(t *testing.T, p, s string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestSourceSkillResolutionPreservesProviderPathsAndLibraryAuthority(t *testing.T) {
	root := t.TempDir()
	lib := contextengine.NewLibrary(filepath.Join(root, "lib"))
	home := filepath.Join(root, "home")
	s := SourceResolver{Library: lib, Home: home, TempDir: t.TempDir()}
	ctx := context.Background()
	dir, _ := lib.SkillDir("fixture")
	sourceWrite(t, filepath.Join(dir, "SKILL.md"), "---\nname: fixture\n---\n# Library\n")
	got, e := s.Resolve(ctx, skillmodel.SkillSourceReq{Kind: "library", Reference: "fixture"})
	if e != nil || got.Name != "fixture" || !strings.Contains(got.Body, "# Library") {
		t.Fatal(got, e)
	}
	// Unlike review provider staging, Eval source deliberately uses .<provider>
	// under captured HOME even for codex and an unknown provider.
	for _, p := range []string{"claude", "codex", "agy", "custom"} {
		sourceWrite(t, filepath.Join(home, "."+p, "skills", "fixture", "SKILL.md"), p)
		got, e = s.Resolve(ctx, skillmodel.SkillSourceReq{Kind: "provider", Reference: "fixture", Provider: &p})
		if e != nil || got.Body != p {
			t.Fatal(got, e)
		}
	}
	if _, e = s.Resolve(ctx, skillmodel.SkillSourceReq{Kind: "provider", Reference: "../escape"}); e == nil || !strings.Contains(e.Error(), "unsafe skill name") {
		t.Fatal(e)
	}
	if _, e = s.Resolve(ctx, skillmodel.SkillSourceReq{Kind: "unknown"}); e == nil || !strings.Contains(e.Error(), "unknown skill source kind 'unknown'") {
		t.Fatal(e)
	}
}
func TestSourcePathSkillResolutionPrefersSkillMarkdownAndFollowsSourceSymlinks(t *testing.T) {
	s := SourceResolver{Library: contextengine.NewLibrary(t.TempDir()), Home: t.TempDir(), TempDir: t.TempDir()}
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "Hello world!")
	sourceWrite(t, filepath.Join(root, "fallback.md"), "fallback")
	sourceWrite(t, filepath.Join(root, "deep", "SKILL.md"), "preferred")
	v, e := s.Resolve(ctx, skillmodel.SkillSourceReq{Kind: "path", Reference: root})
	if e != nil || v.Body != "preferred" || v.Name != "Hello-world" {
		t.Fatal(v, e)
	}
	outside := filepath.Join(t.TempDir(), "actual.md")
	sourceWrite(t, outside, "outside source")
	link := filepath.Join(t.TempDir(), "copy.md")
	if e = os.Symlink(outside, link); e != nil {
		t.Fatal(e)
	}
	v, e = s.Resolve(ctx, skillmodel.SkillSourceReq{Kind: "path", Reference: link})
	if e != nil || v.Body != "outside source" || v.Name != "copy" {
		t.Fatal(v, e)
	}
	file := filepath.Join(t.TempDir(), "Parent Name", "SKILL.md")
	sourceWrite(t, file, "body")
	v, e = s.Resolve(ctx, skillmodel.SkillSourceReq{Kind: "path", Reference: file})
	if e != nil || v.Name != "Parent-Name" {
		t.Fatal(v, e)
	}
}
func TestSourceSkillFileLookupIgnoresHiddenExtensionAndKeepsPathComponents(t *testing.T) {
	s := SourceResolver{Library: contextengine.NewLibrary(t.TempDir()), Home: t.TempDir(), TempDir: t.TempDir()}
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "Named")
	sourceWrite(t, filepath.Join(root, ".md"), "not a markdown extension")
	if _, e := s.Resolve(ctx, skillmodel.SkillSourceReq{Kind: "path", Reference: root}); e == nil {
		t.Fatal("Rust Path::extension has no extension for .md")
	}
	sourceWrite(t, filepath.Join(root, "SKILL.md"), "body")
	v, e := s.Resolve(ctx, skillmodel.SkillSourceReq{Kind: "path", Reference: root + "/./"})
	if e != nil || v.Name != "Named" {
		t.Fatal(v, e)
	}
}
