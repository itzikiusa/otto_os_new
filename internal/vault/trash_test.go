package vault

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceSoftDeleteFolderManifestRestoreAndNoReplace(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Trash", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.CreateFolder(ctx, "w", v.ID, "folder/empty"); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.WriteNote(ctx, "w", v.ID, "folder/a.md", "# Kept", nil); e != nil {
		t.Fatal(e)
	}
	if e = eng.DeleteNote(ctx, "w", v.ID, "folder"); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(root, "folder")); !os.IsNotExist(e) {
		t.Fatal("original not moved", e)
	}
	entries, e := eng.TrashEntries(ctx, "w", v.ID)
	if e != nil || len(entries) != 1 || entries[0].Kind != "dir" || entries[0].OriginalPath != "folder" {
		t.Fatal(entries, e)
	}
	if e = os.Mkdir(filepath.Join(root, "folder"), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e = eng.RestoreTrash(ctx, "w", v.ID, entries[0].ID, nil); e == nil || !strings.Contains(e.Error(), "target exists") {
		t.Fatal("overwrite allowed", e)
	}
	dest := "restored"
	got, e := eng.RestoreTrash(ctx, "w", v.ID, entries[0].ID, &dest)
	if e != nil || got != dest {
		t.Fatal(got, e)
	}
	raw, e := os.ReadFile(filepath.Join(root, "restored/a.md"))
	if e != nil || string(raw) != "# Kept" {
		t.Fatal(string(raw), e)
	}
	if _, e = os.Stat(filepath.Join(root, "restored/empty")); e != nil {
		t.Fatal("empty directory lost", e)
	}
	entries, e = eng.TrashEntries(ctx, "w", v.ID)
	if e != nil || len(entries) != 0 {
		t.Fatal(entries, e)
	}
	if _, e = os.Stat(filepath.Join(root, ".trash/.gitignore")); e != nil {
		t.Fatal(e)
	}
}
func TestSourceTrashLegacyNoReadMutationAndCollisionNames(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Legacy", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(filepath.Join(root, ".trash/old"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, ".trash/old/a.md"), []byte("legacy"), 0600); e != nil {
		t.Fatal(e)
	}
	entries, e := eng.TrashEntries(ctx, "w", v.ID)
	if e != nil || len(entries) != 1 || entries[0].ID != "legacy-"+digest([]byte("old/a.md")) {
		t.Fatal(entries, e)
	}
	if _, e = os.Stat(filepath.Join(root, ".trash/.otto-index")); !os.IsNotExist(e) {
		t.Fatal("legacy listing created manifest storage", e)
	}
	got, e := eng.RestoreTrash(ctx, "w", v.ID, entries[0].ID, nil)
	if e != nil || got != "old/a.md" {
		t.Fatal(got, e)
	}
	for i := 0; i < 2; i++ {
		if _, e = eng.WriteNote(ctx, "w", v.ID, "same.md", "# preserved", nil); e != nil {
			t.Fatal(e)
		}
		if e = eng.DeleteNote(ctx, "w", v.ID, "same.md"); e != nil {
			t.Fatal(e)
		}
	}
	entries, e = eng.TrashEntries(ctx, "w", v.ID)
	if e != nil || len(entries) != 2 || entries[0].StoredPath == entries[1].StoredPath {
		t.Fatal(entries, e)
	}
	for _, entry := range entries {
		raw, e := os.ReadFile(filepath.Join(root, ".trash", entry.StoredPath))
		if e != nil || string(raw) != "# preserved" {
			t.Fatal(string(raw), e)
		}
	}
}
func TestSourceRestoreRevisionCASAndCreationBeforeRefusal(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	v, e := eng.Register(ctx, "w", "Revisions", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	first, e := eng.WriteNote(ctx, "w", v.ID, "a.md", "one", nil)
	if e != nil {
		t.Fatal(e)
	}
	rows, e := eng.Revisions(ctx, "w", v.ID, nil)
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	creation := rows[0].ID
	if e = eng.RestoreRevision(ctx, "w", v.ID, creation, "before", first.Hash); e == nil || !strings.Contains(e.Error(), "no prior content") {
		t.Fatal(e)
	}
	second, e := eng.WriteNote(ctx, "w", v.ID, "a.md", "two", &first.Hash)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.RestoreRevision(ctx, "w", v.ID, creation, "after", first.Hash); e == nil || !strings.Contains(e.Error(), "changed on disk") {
		t.Fatal(e)
	}
	if e = eng.RestoreRevision(ctx, "w", v.ID, creation, "after", second.Hash); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(filepath.Join(root, "a.md"))
	if e != nil || string(raw) != "one" {
		t.Fatal(string(raw), e)
	}
	rows, e = eng.Revisions(ctx, "w", v.ID, nil)
	if e != nil || len(rows) != 3 {
		t.Fatal(rows, e)
	}
}
