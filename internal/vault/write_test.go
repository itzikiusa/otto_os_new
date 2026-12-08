package vault

import (
	"context"
	"os"
	"otto/internal/secretpaths"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSourceNoteWriteCASHistoryAndImmediateLinkPublication(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Writes", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	empty := ""
	meta, e := eng.WriteNote(ctx, "w", v.ID, " ./new.md ", "# New\n\n[[future]]", &empty)
	if e != nil {
		t.Fatal(e)
	}
	if meta.Path != "new.md" || meta.Hash != digest([]byte("# New\n\n[[future]]")) {
		t.Fatal(meta)
	}
	before := meta.Hash
	var wg sync.WaitGroup
	var wins atomic.Int64
	for _, content := range []string{"# Winner one", "# Winner two"} {
		wg.Add(1)
		go func(content string) {
			defer wg.Done()
			if _, e := eng.WriteNote(ctx, "w", v.ID, "new.md", content, &before); e == nil {
				wins.Add(1)
			} else if !strings.Contains(e.Error(), "note changed on disk") {
				t.Errorf("CAS failure %v", e)
			}
		}(content)
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatal("CAS winners", wins.Load())
	}
	rows, e := eng.Revisions(ctx, "w", v.ID, nil)
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "ref.md", "[[future]]", nil); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "future.md", "# Future", nil); e != nil {
		t.Fatal(e)
	}
	links, e := eng.store.Outgoing(ctx, v.ID, "ref.md")
	if e != nil || len(links) != 1 || links[0].DstPath == nil || *links[0].DstPath != "future.md" {
		t.Fatal(links, e)
	}
	note, e := eng.Note(ctx, "w", v.ID, "new.md")
	if e != nil || !strings.HasPrefix(note.Raw, "# Winner") {
		t.Fatal(note, e)
	}
}
func TestSourceTextArtifactsTypedLimitsAndHistoryFailureLeavesOriginal(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Artifacts", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	f, e := eng.WriteTextFile(ctx, "w", v.ID, "api/openapi.YAML", "openapi: 3.1.0", nil)
	if e != nil || f.Path != "api/openapi.YAML" || f.Size != 14 {
		t.Fatal(f, e)
	}
	if _, e = eng.WriteTextFile(ctx, "w", v.ID, "bad.js", "x", nil); e == nil || !strings.Contains(e.Error(), "unsupported media type") {
		t.Fatal(e)
	}
	if _, e = eng.WriteTextFile(ctx, "w", v.ID, "big.txt", strings.Repeat("x", int(MaxFTSBytes)+1), nil); e == nil || !strings.Contains(e.Error(), "payload too large") {
		t.Fatal(e)
	}
	wrong := "wrong"
	if _, e = eng.WriteTextFile(ctx, "w", v.ID, "api/openapi.YAML", "changed", &wrong); e == nil || !strings.Contains(e.Error(), "text artifact changed on disk") {
		t.Fatal(e)
	}
	if e = os.Rename(filepath.Join(root, ".otto-history"), filepath.Join(root, "saved-history")); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, ".otto-history"), []byte("blocks history"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteTextFile(ctx, "w", v.ID, "api/openapi.YAML", "must not land", &f.Hash); e == nil {
		t.Fatal("unwritable history accepted")
	}
	raw, e := os.ReadFile(filepath.Join(root, "api/openapi.YAML"))
	if e != nil || string(raw) != "openapi: 3.1.0" {
		t.Fatal(string(raw), e)
	}
}
func TestSourceLegacyBroadRootWriteGuardAsymmetryIsPreservedPrivately(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	protected := filepath.Join(root, "synthetic-otto-state")
	if e := os.Mkdir(protected, 0700); e != nil {
		t.Fatal(e)
	}
	eng.options.Policy = secretpaths.NewProtectedSet(secretpaths.Env{Home: eng.home(), DataDir: protected})
	v, e := eng.RegisterAs(ctx, "w", "Root-approved broad fixture", &root, false, true)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "synthetic-otto-state/private.md", "# Private fixture", nil); e != nil {
		t.Fatal("source write path has no extra protected guard", e)
	}
	if _, e = eng.Note(ctx, "w", v.ID, "synthetic-otto-state/private.md"); e == nil {
		t.Fatal("source read guard must still refuse protected subtree")
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "outside.txt", "no", nil); e == nil {
		t.Fatal("note extension")
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, ".ssh/secret.md", "no", nil); e == nil {
		t.Fatal("hidden segment")
	}
	outside := t.TempDir()
	if e = os.Symlink(outside, filepath.Join(root, "redirect")); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteTextFile(ctx, "w", v.ID, "redirect/a.txt", "no", nil); e == nil {
		t.Fatal("parent symlink followed")
	}
	files, e := os.ReadDir(outside)
	if e != nil || len(files) != 0 {
		t.Fatal(files, e)
	}
}
