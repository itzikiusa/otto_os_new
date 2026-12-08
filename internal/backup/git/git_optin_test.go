//go:build !otto_git_plugin_only

package backupgit

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"otto/internal/backup/archivefs"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"otto/internal/orderedjson"
	"path/filepath"
	"strings"
	"testing"
)

func rootGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := gitcmd.HardenedCommand(context.Background(), args...)
	cmd.Dir = repo
	gitcmd.TestHermetic(cmd)
	cmd.Env = append(cmd.Env, "GIT_AUTHOR_NAME=Otto fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Otto fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid")
	b, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("private git %q: %v %s", args, e, b)
	}
	return string(b)
}
func privateRepository(t *testing.T) *Repository {
	t.Helper()
	if os.Getenv("OTTO_BACKUP_TEST_GIT") != "1" {
		t.Skip("root-owned private Git fixture execution")
	}
	dir := t.TempDir()
	rootGit(t, dir, "init", "-b", "main")
	r, e := OpenRepository(context.Background(), dir, gitservice.Options{Lifecycle: context.Background(), Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Otto fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Otto fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func exportFixture(t *testing.T, r *Repository) *ExportPreview {
	t.Helper()
	s, e := SnapshotFromArchive(sample(t))
	if e != nil {
		t.Fatal(e)
	}
	p, e := r.Preview(context.Background(), s)
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.Export(context.Background(), s, p.Token)
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func TestRootOnlyGitStableExportRoundTripAndUnrelatedStaging(t *testing.T) {
	r := privateRepository(t)
	ctx := context.Background()
	if e := os.WriteFile(filepath.Join(r.Path(), "personal.txt"), []byte("staged work"), 0600); e != nil {
		t.Fatal(e)
	}
	rootGit(t, r.Path(), "add", "personal.txt")
	p := exportFixture(t, r)
	first, e := os.ReadFile(filepath.Join(r.Path(), ManifestPath))
	if e != nil {
		t.Fatal(e)
	}
	next := sample(t)
	next.Set("snapshot_at", "later")
	s, e := SnapshotFromArchive(next)
	if e != nil {
		t.Fatal(e)
	}
	p2, e := r.Preview(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range p2.Changes {
		if c.Action != "unchanged" {
			t.Fatal(c)
		}
	}
	if _, e = r.Export(ctx, s, p2.Token); e != nil {
		t.Fatal(e)
	}
	again, _ := os.ReadFile(filepath.Join(r.Path(), ManifestPath))
	if !bytes.Equal(first, again) {
		t.Fatal("manifest changed")
	}
	if _, e = r.Commit(ctx, nil, "snapshot", p.SnapshotDigest); e != nil {
		t.Fatal(e)
	}
	if staged := strings.TrimSpace(rootGit(t, r.Path(), "diff", "--cached", "--name-only")); staged != "personal.txt" {
		t.Fatal(staged)
	}
	if paths := rootGit(t, r.Path(), "ls-tree", "-r", "--name-only", "HEAD"); strings.Contains(paths, "personal.txt") {
		t.Fatal(paths)
	}
	if content := rootGit(t, r.Path(), "show", "HEAD:.otto-sync/files/vault/note.md"); content != "hello" {
		t.Fatal(content)
	}
	if _, e = ReadSnapshot(r.Path()); e != nil {
		t.Fatal(e)
	}
}
func TestRootOnlyGitStalePreviewHeadEditsAndUnlistedSurvival(t *testing.T) {
	r := privateRepository(t)
	ctx := context.Background()
	s, _ := SnapshotFromArchive(sample(t))
	p, e := r.Preview(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	other := privateRepository(t)
	if _, e = other.Export(ctx, s, p.Token); e == nil {
		t.Fatal("cross-repo token accepted")
	}
	rootGit(t, r.Path(), "commit", "--allow-empty", "-m", "independent head")
	if _, e = r.Export(ctx, s, p.Token); e == nil {
		t.Fatal("changed HEAD accepted")
	}
	p = exportFixture(t, r)
	if _, e = r.Commit(ctx, nil, "stale", p.SnapshotDigest); e == nil {
		t.Fatal("expected nil HEAD accepted")
	}
	state, e := r.Status(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Commit(ctx, state.Head, "snapshot", p.SnapshotDigest); e != nil {
		t.Fatal(e)
	}
	unmanaged := filepath.Join(r.Path(), ".otto-sync/files/vault/personal.md")
	os.WriteFile(unmanaged, []byte("personal"), 0600)
	a := sample(t)
	a.Set("files", []any{})
	s, _ = SnapshotFromArchive(a)
	p, e = r.Preview(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Export(ctx, s, p.Token); e != nil {
		t.Fatal(e)
	}
	state, e = r.Status(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Commit(ctx, state.Head, "remove owned file", p.SnapshotDigest); e != nil {
		t.Fatal(e)
	}
	if b, _ := os.ReadFile(unmanaged); string(b) != "personal" {
		t.Fatal("unlisted user file changed")
	}
	if tracked := rootGit(t, r.Path(), "ls-tree", "-r", "--name-only", "HEAD"); strings.Contains(tracked, "note.md") || strings.Contains(tracked, "personal.md") {
		t.Fatal(tracked)
	}
	os.WriteFile(filepath.Join(r.Path(), ".otto-sync/config/settings.json"), []byte("user edit"), 0600)
	if _, e = r.Preview(ctx, s); e == nil {
		t.Fatal("edited managed file accepted")
	}
}
func TestRootOnlyGitAttributesAndRemoteFastForwardDivergence(t *testing.T) {
	r := privateRepository(t)
	ctx := context.Background()
	os.WriteFile(filepath.Join(r.Path(), ".gitattributes"), []byte("*.md text eol=lf\n"), 0600)
	a := sample(t)
	fileValues, _ := a.Get("files")
	file := fileValues.([]any)[0].(*orderedjson.Object)
	contents := []byte("first\r\nsecond\r\n")
	file.Set("sha256", archivefs.Digest(contents))
	file.Set("content_base64", base64.StdEncoding.EncodeToString(contents))
	snapshot, e := SnapshotFromArchive(a)
	if e != nil {
		t.Fatal(e)
	}
	p, e := r.Preview(ctx, snapshot)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Export(ctx, snapshot, p.Token); e != nil {
		t.Fatal(e)
	}
	state, e := r.Commit(ctx, nil, "initial", p.SnapshotDigest)
	if e != nil {
		t.Fatal(e)
	}
	if got := rootGit(t, r.Path(), "show", "HEAD:.otto-sync/files/vault/note.md"); !bytes.Equal([]byte(got), contents) {
		t.Fatal("attributes transformed snapshot", []byte(got))
	}
	bare := t.TempDir()
	rootGit(t, bare, "init", "--bare", "--initial-branch=main")
	rootGit(t, r.Path(), "remote", "add", "origin", bare)
	state, e = r.Sync(ctx, state.Head, "push", "origin")
	if e != nil {
		t.Fatal(e)
	}
	parent := t.TempDir()
	rootGit(t, parent, "clone", bare, "checkout")
	other, e := OpenRepository(ctx, filepath.Join(parent, "checkout"), r.options)
	if e != nil {
		t.Fatal(e)
	}
	first := state.Head
	rootGit(t, r.Path(), "commit", "--allow-empty", "-m", "remote advance")
	state, e = r.Status(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Sync(ctx, state.Head, "push", "origin"); e != nil {
		t.Fatal(e)
	}
	pulled, e := other.Sync(ctx, first, "pull", "origin")
	if e != nil || *pulled.Head != *state.Head {
		t.Fatal(pulled, e)
	}
	rootGit(t, other.Path(), "commit", "--allow-empty", "-m", "local divergence")
	local, _ := other.Status(ctx)
	rootGit(t, r.Path(), "commit", "--allow-empty", "-m", "remote divergence")
	state, _ = r.Status(ctx)
	if _, e = r.Sync(ctx, state.Head, "push", "origin"); e != nil {
		t.Fatal(e)
	}
	if _, e = other.Sync(ctx, local.Head, "pull", "origin"); e == nil {
		t.Fatal("divergence accepted")
	}
	if refs := rootGit(t, other.Path(), "for-each-ref", "refs/otto-sync/"); refs != "" {
		t.Fatal("private ref leaked", refs)
	}
	after, _ := other.Status(ctx)
	if *after.Head != *local.Head {
		t.Fatal("divergent HEAD moved")
	}
}
