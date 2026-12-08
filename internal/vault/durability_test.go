package vault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSourceOversizedShrinkAndLegacyMetadataRepair(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "Threshold", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "b.md", "# Target", nil); err != nil {
		t.Fatal(err)
	}
	large := strings.Repeat("x", int(MaxFTSBytes)+1)
	if err = os.WriteFile(filepath.Join(root, "a.md"), []byte(large), 0600); err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	meta, err := eng.store.NoteMeta(ctx, v.ID, "a.md")
	if err != nil || meta.ContentIndexStatus != ContentSizeLimited {
		t.Fatal(meta, err)
	}
	if _, err = eng.store.pool.Writer.ExecContext(ctx, "UPDATE vault_notes SET content_index_status='full',tags_json='[\"legacy\"]' WHERE vault_id=? AND path='a.md'", v.ID); err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	meta, err = eng.store.NoteMeta(ctx, v.ID, "a.md")
	if err != nil || meta.ContentIndexStatus != ContentSizeLimited || len(meta.Tags) != 0 {
		t.Fatal(meta, err)
	}
	if err = os.WriteFile(filepath.Join(root, "a.md"), []byte("# Small\n[[b]] #tag"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	meta, err = eng.store.NoteMeta(ctx, v.ID, "a.md")
	if err != nil || meta.ContentIndexStatus != ContentFull || len(meta.Tags) != 1 || meta.Tags[0] != "tag" {
		t.Fatal(meta, err)
	}
	backlinks, err := eng.store.Backlinks(ctx, v.ID, "b.md")
	if err != nil || len(backlinks) != 1 {
		t.Fatal(backlinks, err)
	}
}
func TestSourceGeneratedIndexHistoryFailurePreservesOriginalAndIgnoreIsNeverOverwritten(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "History", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "index.md"), []byte("# Keep this original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, ".otto-history"), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.OKFIndexes(ctx, "w", v.ID); err == nil {
		t.Fatal("history failure accepted")
	}
	raw, err := os.ReadFile(filepath.Join(root, "index.md"))
	if err != nil || string(raw) != "# Keep this original" {
		t.Fatal(string(raw), err)
	}
	if err = os.Remove(filepath.Join(root, ".otto-history")); err != nil {
		t.Fatal(err)
	}
	if _, err = eng.WriteNote(ctx, "w", v.ID, "delete.md", "one", nil); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(root, ".trash"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, ".trash/.gitignore"), []byte("mine\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = eng.DeleteNote(ctx, "w", v.ID, "delete.md"); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(filepath.Join(root, ".trash/.gitignore"))
	if err != nil || string(raw) != "mine\n" {
		t.Fatal("human ignore overwritten", string(raw), err)
	}
}
func TestSourceLegacyDuplicateRootsShareCASGate(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, err := eng.Register(ctx, "w", "First", &root, false)
	if err != nil {
		t.Fatal(err)
	}
	first, err := eng.WriteNote(ctx, "w", v.ID, "a.md", "# Initial", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := eng.store.pool.Writer.ExecContext(ctx, "INSERT INTO vaults(ws_id,name,root_path,okf,created_at) VALUES('other','Legacy',?,0,'2026-10-18')", root)
	if err != nil {
		t.Fatal(err)
	}
	other, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if err = eng.Scan(ctx, other); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	var won atomic.Int64
	for _, id := range []int64{v.ID, other} {
		group.Add(1)
		go func(id int64) {
			defer group.Done()
			if _, err := eng.WriteNote(ctx, "w", id, "a.md", "changed", &first.Hash); err == nil {
				won.Add(1)
			} else if !strings.Contains(err.Error(), "changed on disk") {
				t.Error(err)
			}
		}(id)
	}
	group.Wait()
	if won.Load() != 1 {
		t.Fatal("legacy roots have independent CAS gates", won.Load())
	}
}
