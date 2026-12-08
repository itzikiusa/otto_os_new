package vault

import (
	"context"
	"errors"
	"otto/internal/core"
	"reflect"
	"testing"
)

func TestSourceWarmDirectoriesAndResolverTrackDeltas(t *testing.T) {
	ix := newVaultIndexes()
	a := prepared("a/deep/one.md", "One", "body", nil, nil)
	b := prepared("a/deep/two.md", "Two", "body", nil, nil)
	reserved := prepared("index.md", "Index", "body", nil, nil)
	reserved.Row.Reserved = true
	for _, n := range []PreparedNote{a, b, reserved} {
		ix.upsert(noteRecord(n.Row))
	}
	ix.upsert(fileRecord("photo.png"))
	root := ix.dir("")
	if len(root) != 3 || root[0].Kind != "dir" || root[0].Path != "a" || root[0].Children != 2 || root[1].Path != "index.md" {
		t.Fatal(root)
	}
	deep := ix.dir("a")
	if len(deep) != 1 || deep[0].Path != "a/deep" || deep[0].Children != 2 {
		t.Fatal(deep)
	}
	if hit := ix.resolver.Resolve("index.md", "one"); hit == nil || *hit != a.Row.Path {
		t.Fatal(hit)
	}
	a.Row.Title = "Changed"
	ix.upsert(noteRecord(a.Row))
	if ix.dir("")[0].Children != 2 {
		t.Fatal("upsert inflated directory")
	}
	ix.remove(a.Row.Path)
	ix.remove(b.Row.Path)
	if got := ix.dir(""); len(got) != 2 || got[0].Path != "index.md" {
		t.Fatal(got)
	}
	if hit := ix.resolver.Resolve("index.md", "one"); hit != nil {
		t.Fatal(hit)
	}
}
func TestSourceIndexHydrationAndRetirement(t *testing.T) {
	repo, _ := storeFixture(t)
	ctx := context.Background()
	id, e := repo.CreateVault(ctx, "w", "hydrate", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	n := prepared("a/note.md", "Title", "body", nil, nil)
	n.Row.AliasesJSON = `["Alternate"]`
	if e = repo.indexNote(ctx, id, n, nil, FtsUnavailable); e != nil {
		t.Fatal(e)
	}
	if e = repo.UpsertFile(ctx, id, "a/asset.png", 4, 1); e != nil {
		t.Fatal(e)
	}
	state := newIndexState()
	if e = state.ensure(ctx, repo, id); e != nil {
		t.Fatal(e)
	}
	if !state.linksDirty.Load() {
		t.Fatal("cold hydration must request link repair")
	}
	state.cacheMu.RLock()
	cache := state.cache
	note := cache.records["a/note.md"]
	state.cacheMu.RUnlock()
	if !reflect.DeepEqual(note.SearchLC, []string{"title", "a/note.md", "alternate"}) || note.GraphSig != nil {
		t.Fatal(note)
	}
	if hit := cache.resolver.Resolve("index.md", "asset.png"); hit == nil {
		t.Fatal(hit)
	}
	state.retire()
	e = state.ensure(ctx, repo, id)
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.Conflict || typed.Detail != "Vault was unregistered" {
		t.Fatal(e)
	}
	state.cacheMu.RLock()
	empty := state.cache == nil
	state.cacheMu.RUnlock()
	if !empty {
		t.Fatal("retired cache retained")
	}
}
func TestSourceScanFenceIsBoundaryAwareAndHydrationWaitIsCancelable(t *testing.T) {
	state := newIndexState()
	epoch := state.startScan()
	state.mutated([]string{"folder", "other.md"})
	for _, path := range []string{"folder", "folder/a.md", "other.md"} {
		if !state.changedSince(path, epoch) {
			t.Fatal("unfenced", path)
		}
	}
	if state.changedSince("folderish/a.md", epoch) {
		t.Fatal("nonboundary prefix matched")
	}
	state.finishScan()
	if state.changedSince("folder/a.md", epoch) {
		t.Fatal("fence retained after scan")
	}
	repo, _ := storeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	unlock, e := state.lockPublication(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	cancel()
	e = state.ensure(ctx, repo, 1)
	unlock()
	if e == nil {
		t.Fatal("canceled hydration acquired publication")
	}
}
