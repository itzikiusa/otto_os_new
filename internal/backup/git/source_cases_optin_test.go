//go:build !otto_git_plugin_only

package backupgit

import (
	"bytes"
	"context"
	"os"
	"otto/internal/orderedjson"
	"path/filepath"
	"strings"
	"testing"
)

func sourceCommit(t *testing.T, r *Repository, a *orderedjson.Object) GitStatus {
	t.Helper()
	ctx := context.Background()
	s, e := SnapshotFromArchive(a)
	if e != nil {
		t.Fatal(e)
	}
	p, e := r.Preview(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Export(ctx, s, p.Token); e != nil {
		t.Fatal(e)
	}
	state, e := r.Commit(ctx, p.Status.Head, "test: save snapshot", p.SnapshotDigest)
	if e != nil {
		t.Fatal(e)
	}
	return state
}
func equalValue(t *testing.T, a, b any) {
	t.Helper()
	x, e := orderedjson.Marshal(a)
	if e != nil {
		t.Fatal(e)
	}
	y, e := orderedjson.Marshal(b)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(x, y) {
		t.Fatal("source Values differ", string(x), string(y))
	}
}
func TestRootOnlyGitSourceStableRoundTrip(t *testing.T) {
	r := privateRepository(t)
	ctx := context.Background()
	os.WriteFile(filepath.Join(r.Path(), "personal.txt"), []byte("keep"), 0600)
	s, _ := SnapshotFromArchive(sample(t))
	p, e := r.Preview(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Export(ctx, s, p.Token); e != nil {
		t.Fatal(e)
	}
	first, e := os.ReadFile(filepath.Join(r.Path(), ManifestPath))
	if e != nil {
		t.Fatal(e)
	}
	a := sample(t)
	a.Set("snapshot_at", "later")
	next, _ := SnapshotFromArchive(a)
	p, e = r.Preview(ctx, next)
	if e != nil {
		t.Fatal(e)
	}
	for _, change := range p.Changes {
		if change.Action != "unchanged" {
			t.Fatal(change)
		}
	}
	if _, e = r.Export(ctx, next, p.Token); e != nil {
		t.Fatal(e)
	}
	second, e := os.ReadFile(filepath.Join(r.Path(), ManifestPath))
	if e != nil || !bytes.Equal(first, second) {
		t.Fatal("manifest changed", e)
	}
	foreign, e := os.ReadFile(filepath.Join(r.Path(), "personal.txt"))
	if e != nil || string(foreign) != "keep" {
		t.Fatal("foreign file changed", e)
	}
	restored, e := ReadSnapshot(r.Path())
	if e != nil {
		t.Fatal(e)
	}
	expected := sample(t)
	equalValue(t, field(restored, "records"), field(expected, "records"))
	equalValue(t, field(restored, "files"), field(expected, "files"))
}
func TestRootOnlyGitSourceStalePreviewAndManagedEdit(t *testing.T) {
	r := privateRepository(t)
	ctx := context.Background()
	s, _ := SnapshotFromArchive(sample(t))
	p, e := r.Preview(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(r.Path(), Directory)
	os.Mkdir(dir, 0700)
	personal := filepath.Join(dir, "personal")
	os.WriteFile(personal, []byte("keep"), 0600)
	if _, e = r.Export(ctx, s, p.Token); e == nil {
		t.Fatal("source stale directory accepted")
	}
	// Only this disposable fixture's successfully created entries are removed.
	os.Remove(personal)
	os.Remove(dir)
	p, e = r.Preview(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Export(ctx, s, p.Token); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(filepath.Join(r.Path(), ".otto-sync/config/settings.json"), []byte("user edit"), 0600)
	if _, e = r.Preview(ctx, s); e == nil {
		t.Fatal("source edited managed file accepted")
	}
}
func TestRootOnlyGitSourceSymlinkAndTraversal(t *testing.T) {
	r := privateRepository(t)
	outside := t.TempDir()
	if e := os.Symlink(outside, filepath.Join(r.Path(), Directory)); e != nil {
		t.Fatal(e)
	}
	s, _ := SnapshotFromArchive(sample(t))
	if _, e := r.Preview(context.Background(), s); e == nil {
		t.Fatal("source symlink accepted")
	}
	a := sample(t)
	files, _ := a.Get("files")
	files.([]any)[0].(*orderedjson.Object).Set("path", "../outside")
	if _, e := SnapshotFromArchive(a); e == nil {
		t.Fatal("source traversal accepted")
	}
}
func TestRootOnlyGitSourceRemoteSnapshotFastForwardAndDivergence(t *testing.T) {
	r := privateRepository(t)
	ctx := context.Background()
	bare := t.TempDir()
	rootGit(t, bare, "init", "--bare", "--initial-branch=main")
	rootGit(t, r.Path(), "remote", "add", "origin", bare)
	first := sourceCommit(t, r, sample(t))
	if _, e := r.Sync(ctx, first.Head, "push", "origin"); e != nil {
		t.Fatal(e)
	}
	parent := t.TempDir()
	rootGit(t, parent, "clone", bare, "checkout")
	other, e := OpenRepository(ctx, filepath.Join(parent, "checkout"), r.options)
	if e != nil {
		t.Fatal(e)
	}
	changed := sample(t)
	records, _ := changed.Get("records")
	settings, _ := records.(*orderedjson.Object).Get("settings")
	settings.([]any)[0].(*orderedjson.Object).Set("value", "light")
	second := sourceCommit(t, r, changed)
	if _, e = r.Sync(ctx, second.Head, "push", "origin"); e != nil {
		t.Fatal(e)
	}
	pulled, e := other.Sync(ctx, first.Head, "pull", "origin")
	if e != nil || !sameHead(pulled.Head, second.Head) {
		t.Fatal("source fast forward differs", pulled, e)
	}
	restored, e := ReadSnapshot(other.Path())
	if e != nil {
		t.Fatal(e)
	}
	equalValue(t, field(restored, "records"), field(changed, "records"))
	local := filepath.Join(other.Path(), "local.txt")
	os.WriteFile(local, []byte("local"), 0600)
	rootGit(t, other.Path(), "add", "local.txt")
	rootGit(t, other.Path(), "commit", "-m", "test: local independent change")
	divergent, e := other.Status(ctx)
	if e != nil {
		t.Fatal(e)
	}
	settings.([]any)[0].(*orderedjson.Object).Set("value", "system")
	third := sourceCommit(t, r, changed)
	if _, e = r.Sync(ctx, third.Head, "push", "origin"); e != nil {
		t.Fatal(e)
	}
	if _, e = other.Sync(ctx, divergent.Head, "pull", "origin"); e == nil {
		t.Fatal("source divergence accepted")
	}
	after, e := other.Status(ctx)
	if e != nil || !sameHead(after.Head, divergent.Head) {
		t.Fatal("divergent HEAD moved", after, e)
	}
	if refs := rootGit(t, other.Path(), "for-each-ref", "refs/otto-sync/"); refs != "" {
		t.Fatal("private ref retained", refs)
	}
	b, e := os.ReadFile(local)
	if e != nil || string(b) != "local" {
		t.Fatal("local file changed", e)
	}
}
func TestRootOnlyGitSourceRemovedOwnedAndUnlistedPreserved(t *testing.T) {
	r := privateRepository(t)
	sourceCommit(t, r, sample(t))
	personal := filepath.Join(r.Path(), ".otto-sync/files/vault/personal.md")
	os.WriteFile(personal, []byte("personal"), 0600)
	a := sample(t)
	a.Set("files", []any{})
	sourceCommit(t, r, a)
	if _, e := os.Stat(filepath.Join(r.Path(), ".otto-sync/files/vault/note.md")); !os.IsNotExist(e) {
		t.Fatal("owned removal missing", e)
	}
	if b, e := os.ReadFile(personal); e != nil || string(b) != "personal" {
		t.Fatal("unlisted file changed", e)
	}
	tracked := rootGit(t, r.Path(), "ls-tree", "-r", "--name-only", "HEAD")
	if strings.Contains(tracked, ".otto-sync/files/vault/note.md") {
		t.Fatal("removed file still committed", tracked)
	}
	if strings.Contains(tracked, ".otto-sync/files/vault/personal.md") {
		t.Fatal("unlisted file committed", tracked)
	}
}
func TestRootOnlyGitSourceChangedHEADAndCrossRepo(t *testing.T) {
	r := privateRepository(t)
	ctx := context.Background()
	s, _ := SnapshotFromArchive(sample(t))
	p, e := r.Preview(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	other := privateRepository(t)
	if _, e = other.Export(ctx, s, p.Token); e == nil {
		t.Fatal("cross repo token accepted")
	}
	if _, e = os.Stat(filepath.Join(other.Path(), Directory)); !os.IsNotExist(e) {
		t.Fatal("stale export created snapshot", e)
	}
	rootGit(t, r.Path(), "commit", "--allow-empty", "-m", "test: independent head")
	if _, e = r.Export(ctx, s, p.Token); e == nil {
		t.Fatal("changed HEAD export accepted")
	}
	p, e = r.Preview(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Export(ctx, s, p.Token); e != nil {
		t.Fatal(e)
	}
	if _, e = r.Commit(ctx, nil, "test: stale snapshot", p.SnapshotDigest); e == nil {
		t.Fatal("changed HEAD commit accepted")
	}
}
