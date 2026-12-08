package vault

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"otto/internal/state"
	"path/filepath"
	"sync"
	"testing"
)

func storeFixture(t *testing.T) (*Store, *state.Store) {
	t.Helper()
	s, e := sealedPool.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return NewStore(s), s
}
func TestSourceGlobalRegistrationIsSerializedAcrossWorkspaces(t *testing.T) {
	repo, _ := storeFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	var wg sync.WaitGroup
	ids := make(chan int64, 2)
	errs := make(chan error, 2)
	for _, ws := range []string{"one", "two"} {
		wg.Add(1)
		go func(ws string) {
			defer wg.Done()
			id, e := repo.CreateVault(ctx, ws, "Vault", root, true)
			if e != nil {
				errs <- e
			} else {
				ids <- id
			}
		}(ws)
	}
	wg.Wait()
	close(ids)
	close(errs)
	if len(ids) != 1 || len(errs) != 1 {
		t.Fatal(len(ids), len(errs))
	}
	e := <-errs
	var problem core.Error
	if !errors.As(e, &problem) || problem.Kind != core.Conflict {
		t.Fatal(e)
	}
	rows, e := repo.ListVaults(ctx)
	if e != nil || len(rows) != 1 || rows[0].RootPath != root || rows[0].Notes != 0 || rows[0].Links != 0 {
		t.Fatal(rows, e)
	}
}
func TestSourceVaultMetadataPatchAndUnregisterNeverTouchFiles(t *testing.T) {
	repo, s := storeFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "original.md"), []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	id, e := repo.CreateVault(ctx, "ws", "Original", root, false)
	if e != nil {
		t.Fatal(e)
	}
	name := "  source store preserves name verbatim  "
	yes := true
	if e = repo.PatchVault(ctx, id, &name, &yes); e != nil {
		t.Fatal(e)
	}
	if e = repo.SetScanState(ctx, id, "idle", true); e != nil {
		t.Fatal(e)
	}
	rec, e := repo.GetVaultMetadata(ctx, id)
	if e != nil || rec.Name != name || !rec.OKF || rec.ScanState != "idle" || rec.LastScanAt == nil {
		t.Fatal(rec, e)
	}
	if _, e = s.Writer.ExecContext(ctx, "INSERT INTO vault_notes(vault_id,path,title,frontmatter_json,tags_json,aliases_json,headings_json,hash) VALUES(?,?,?,?,?,?,?,?)", id, "a.md", "A", "null", "[]", "[]", "[]", "h"); e != nil {
		t.Fatal(e)
	}
	plain, e := repo.GetVaultMetadata(ctx, id)
	if e != nil || plain.Notes != 0 {
		t.Fatal(plain, e)
	}
	counted, e := repo.GetVault(ctx, id)
	if e != nil || counted.Notes != 1 {
		t.Fatal(counted, e)
	}
	st, counts, e := repo.StatusWith(ctx, id, nil)
	if e != nil || st.Notes != 1 || counts.Notes != 1 || st.Generation != nil {
		t.Fatal(st, counts, e)
	}
	// Cached counts are authoritative only when an engine has fenced generation.
	cached := StatusCounts{Notes: 42}
	st, _, e = repo.StatusWith(ctx, id, &cached)
	if e != nil || st.Notes != 42 {
		t.Fatal(st, e)
	}
	if e = repo.DeleteVault(ctx, id); e != nil {
		t.Fatal(e)
	}
	_, e = repo.GetVault(ctx, id)
	var problem core.Error
	if !errors.As(e, &problem) || problem.Kind != core.NotFound {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(filepath.Join(root, "original.md"))
	if e != nil || string(raw) != "keep" {
		t.Fatal(string(raw), e)
	}
}
func TestLegacyDuplicateRegistrationListsOldestRoot(t *testing.T) {
	repo, s := storeFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	id, e := repo.CreateVault(ctx, "one", "First", root, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.ExecContext(ctx, "INSERT INTO vaults(ws_id,name,root_path,okf,created_at) VALUES('two','Legacy',?,0,'now')", root); e != nil {
		t.Fatal(e)
	}
	rows, e := repo.ListVaults(ctx)
	if e != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatal(rows, e)
	}
}

func TestSourceLegacyIntegerBooleanIsNonzero(t *testing.T) {
	repo, s := storeFixture(t)
	ctx := context.Background()
	id, e := repo.CreateVault(ctx, "ws", "legacy", t.TempDir(), false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.ExecContext(ctx, "UPDATE vaults SET okf=2 WHERE id=?", id); e != nil {
		t.Fatal(e)
	}
	v, e := repo.GetVault(ctx, id)
	if e != nil || !v.OKF {
		t.Fatal(v, e)
	}
	v, e = repo.GetVaultMetadata(ctx, id)
	if e != nil || !v.OKF {
		t.Fatal(v, e)
	}
}
