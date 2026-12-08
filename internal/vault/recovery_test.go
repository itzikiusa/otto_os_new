package vault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceRevisionPrepareCommitCoalesceAndHardLinkedBefore(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	if p, e := prepareRevision(root, "a.md", []byte("same"), []byte("same"), "note write", true); e != nil || p != nil {
		t.Fatalf("noop %v %v", p, e)
	}
	p, e := prepareRevision(root, "a.md", nil, []byte("one"), "note write", true)
	if e != nil {
		t.Fatal(e)
	}
	if names, e := recoveryNames(root, ".otto-history"); e != nil || len(names) != 1 {
		t.Fatal(names, e)
	}
	if _, e = os.Stat(filepath.Join(root, ".otto-history", p.revision.ID, "meta.json")); !os.IsNotExist(e) {
		t.Fatal("prepared record visible", e)
	}
	if e = commitRevision(root, p); e != nil {
		t.Fatal(e)
	}
	id := p.revision.ID
	next, e := prepareRevision(root, "a.md", []byte("one"), []byte("two"), "note write", true)
	if e != nil {
		t.Fatal(e)
	}
	if next.revision.ID != id || next.revision.BeforeHash != nil || next.revision.Committed {
		t.Fatal("coalescing origin lost", next)
	}
	old := filepath.Join(root, ".otto-history", id, "a-"+digest([]byte("one")))
	if _, e = os.Stat(old); e != nil {
		t.Fatal("old body removed before commit", e)
	}
	if e = commitRevision(root, next); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(old); !os.IsNotExist(e) {
		t.Fatal("superseded body retained", e)
	}
	third, e := prepareRevision(root, "a.md", []byte("two"), []byte("three"), "note write", false)
	if e != nil {
		t.Fatal(e)
	}
	if third.revision.ID == id {
		t.Fatal("non-autosave coalesced")
	}
	before, e := os.Stat(filepath.Join(root, ".otto-history/.blobs", digest([]byte("two"))))
	if e != nil {
		t.Fatal(e)
	}
	prior, e := os.Stat(filepath.Join(root, ".otto-history", id, "a-"+digest([]byte("two"))))
	if e != nil {
		t.Fatal(e)
	}
	if !os.SameFile(before, prior) {
		t.Fatal("before body was copied instead of hard-linked")
	}
	if e = commitRevision(root, third); e != nil {
		t.Fatal(e)
	}
	raw, e := recoveryRead(ctx, root, ".otto-history/.gitignore")
	if e != nil || string(raw) != recoveryGitignore {
		t.Fatal(string(raw), e)
	}
	if e = os.Remove(filepath.Join(root, ".otto-history/.gitignore")); e != nil {
		t.Fatal(e)
	}
	ignoreRecoveryDir(root, ".otto-history")
	if _, e = os.Stat(filepath.Join(root, ".otto-history/.gitignore")); e != nil {
		t.Fatal("deleted ignore not recreated", e)
	}
}

func TestSourceRevisionWindowReasonContinuityAndEmptyCreation(t *testing.T) {
	root := t.TempDir()
	p, e := prepareRevision(root, "empty.md", nil, []byte{}, "note write", true)
	if e != nil || p == nil {
		t.Fatal("missing vs empty collapsed", p, e)
	}
	if e = commitRevision(root, p); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name, reason string
		before       []byte
		expire       bool
	}{{"reason", "artifact write", []byte{}, false}, {"external", "note write", []byte("outside"), false}, {"window", "note write", []byte{}, true}} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.expire {
				recoveryState.Lock()
				v := recoveryState.open[recoveryKey{root, "empty.md"}]
				v.opened = time.Now().Add(-300 * time.Second)
				recoveryState.open[recoveryKey{root, "empty.md"}] = v
				recoveryState.Unlock()
			}
			n, e := prepareRevision(root, "empty.md", tc.before, []byte(tc.name), tc.reason, true)
			if e != nil {
				t.Fatal(e)
			}
			if n.revision.ID == p.revision.ID {
				t.Fatal("invalid autosave reuse")
			}
		})
	}
}

func TestSourceRevisionReadChecksumLegacyAndRawPathFilter(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Recovery", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	p, e := prepareRevision(root, "a.md", []byte("before"), []byte("after"), "note write", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = commitRevision(root, p); e != nil {
		t.Fatal(e)
	}
	got, e := eng.Revision(ctx, "w", v.ID, p.revision.ID)
	if e != nil || got.Before == nil || *got.Before != "before" || got.After != "after" || !got.Revision.Committed {
		t.Fatal(got, e)
	}
	path := "a.md"
	rows, e := eng.RevisionsPage(ctx, "w", v.ID, &path, nil)
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	path = "./a.md"
	rows, e = eng.RevisionsPage(ctx, "w", v.ID, &path, nil)
	if e != nil || len(rows) != 0 {
		t.Fatal("filter must use caller's raw path", rows, e)
	}
	bad := "../bad"
	if _, e = eng.RevisionsPage(ctx, "w", v.ID, nil, &bad); e == nil {
		t.Fatal("invalid cursor accepted")
	}
	dir := filepath.Join(root, ".otto-history", p.revision.ID)
	if e = os.WriteFile(filepath.Join(dir, "after"), []byte("legacy"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.Revision(ctx, "w", v.ID, p.revision.ID); e == nil || !strings.Contains(e.Error(), "checksum") {
		t.Fatal("legacy priority/checksum missing", e)
	}
	if e = os.WriteFile(filepath.Join(dir, "after"), []byte("after"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(filepath.Join(dir, "a-"+digest([]byte("after")))); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.Revision(ctx, "w", v.ID, p.revision.ID); e != nil {
		t.Fatal("legacy body fallback", e)
	}
}

func TestSourceRecoveryHiddenSymlinkRefusal(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if e := os.Symlink(outside, filepath.Join(root, ".otto-history")); e != nil {
		t.Fatal(e)
	}
	if _, e := prepareRevision(root, "a.md", nil, []byte("secret"), "note write", false); e == nil {
		t.Fatal("hidden symlink followed")
	}
	names, e := os.ReadDir(outside)
	if e != nil || len(names) != 0 {
		t.Fatal("outside changed", names, e)
	}
}

func TestSourceRevisionPathIndexAvoidsUnrelatedMetadataAndSurvivesColdCache(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Indexed history", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 205; i++ {
		p, e := prepareRevision(root, "target.md", nil, []byte("value"), "note write", false)
		if e != nil {
			t.Fatal(e)
		}
		if e = commitRevision(root, p); e != nil {
			t.Fatal(e)
		}
	}
	other, e := prepareRevision(root, "other.md", nil, []byte("unrelated"), "note write", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = commitRevision(root, other); e != nil {
		t.Fatal(e)
	}
	path := "target.md"
	rows, e := eng.Revisions(ctx, "w", v.ID, &path)
	if e != nil || len(rows) != 200 {
		t.Fatal(len(rows), e)
	}
	for i := 1; i < len(rows); i++ {
		if rows[i-1].ID < rows[i].ID {
			t.Fatal("not newest first")
		}
	}
	cursor := rows[len(rows)-1].ID
	older, e := eng.RevisionsPage(ctx, "w", v.ID, &path, &cursor)
	if e != nil || len(older) != 5 {
		t.Fatal(len(older), e)
	}
	// A known unrelated entry must not be opened while selecting this path.
	meta := filepath.Join(root, ".otto-history", other.revision.ID, "meta.json")
	if e = os.Rename(meta, meta+".retained"); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink("meta.json.retained", meta); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.Revisions(ctx, "w", v.ID, &path); e != nil {
		t.Fatal("warm index opened unrelated metadata", e)
	}
	recoveryState.Lock()
	delete(recoveryState.paths, root)
	recoveryState.Unlock()
	if _, e = eng.Revisions(ctx, "w", v.ID, &path); e != nil {
		t.Fatal("cold cache ignored persisted path index", e)
	}
	// A crash between body and meta writes leaves an invisible revision; adding
	// its meta later is learned on the next listing and appended to the cache.
	pending, e := prepareRevision(root, "target.md", nil, []byte("after orphan"), "note write", false)
	if e != nil {
		t.Fatal(e)
	}
	names, e := revisionIDs(root, &path, nil, 300)
	if e != nil || len(names) != 205 {
		t.Fatal(len(names), e)
	}
	if e = commitRevision(root, pending); e != nil {
		t.Fatal(e)
	}
	names, e = revisionIDs(root, &path, nil, 300)
	if e != nil || len(names) != 206 {
		t.Fatal(len(names), e)
	}
}
func TestSourceLegacyTrashCoverageChecksWholePathComponents(t *testing.T) {
	items := []WalkEntry{{Rel: "kept"}, {Rel: "dir/child/a.md"}, {Rel: "directory/a.md"}, {Rel: "other.md"}}
	rows := legacyTrashEntries(items, map[string]bool{"kept": true, "dir": true})
	if len(rows) != 2 || rows[0].StoredPath != "directory/a.md" || rows[1].StoredPath != "other.md" {
		t.Fatal(rows)
	}
}
