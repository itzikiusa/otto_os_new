//go:build !otto_git_plugin_only

package backupgit

import (
	"context"
	"os"
	"otto/internal/backup/archive"
	"otto/internal/state"
	"otto/internal/vault"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func actualArchiveHost(t *testing.T) (*archive.Engine, *state.Store, string) {
	t.Helper()
	store, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	home := t.TempDir()
	v, e := vault.New(context.Background(), store, vault.Options{Home: &home, DisableWatch: true})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { v.Close() })
	data := t.TempDir()
	host, e := archive.New(archive.Options{Lifecycle: context.Background(), Store: store, DataDir: data, Version: "test", Vault: v})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { host.Close() })
	return host, store, data
}

// Original registered_vault_git_export_does_not_capture_itself uses the same
// actual repository as a registered Vault root and compares successive exports.
func TestRootOnlyGitRegisteredVaultSelfCaptureAndActualRestoreTransport(t *testing.T) {
	repo := privateRepository(t)
	ctx := context.Background()
	source, store, _ := actualArchiveHost(t)
	if _, e := store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('snapshot-ws','Snapshot',?,'2026-01-01T00:00:00Z')`, repo.Path()); e != nil {
		t.Fatal(e)
	}
	if _, e := store.Writer.Exec(`INSERT INTO vaults(id,ws_id,name,root_path,created_at)VALUES(400,'snapshot-ws','Snapshot Vault',?,'2026-01-01T00:00:00Z')`, repo.Path()); e != nil {
		t.Fatal(e)
	}
	document := []byte("# Complete document\n")
	if e := os.WriteFile(filepath.Join(repo.Path(), "guide.md"), document, 0600); e != nil {
		t.Fatal(e)
	}
	first, e := source.BuildSnapshot(ctx, archive.SnapshotOptions{Portable: true, IncludeFiles: true})
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, file := range first.Files {
		found = found || file.Path == "guide.md"
	}
	if !found {
		t.Fatal("registered Vault guide omitted")
	}
	initial, e := SnapshotFromArchive(first.Value())
	if e != nil {
		t.Fatal(e)
	}
	transport, e := New(source, repo.options)
	if e != nil {
		t.Fatal(e)
	}
	defer transport.Close()
	status, e := transport.RepoStatus(ctx, RepoRequest{repo.Path()})
	if e != nil || status.RepoPath != repo.Path() {
		t.Fatal(status, e)
	}
	preview, e := transport.Preview(ctx, RepoRequest{repo.Path()})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = transport.Export(ctx, ExportRequest{repo.Path(), preview.Token}); e != nil {
		t.Fatal(e)
	}
	second, e := source.BuildSnapshot(ctx, archive.SnapshotOptions{Portable: true, IncludeFiles: true})
	if e != nil {
		t.Fatal(e)
	}
	for _, file := range second.Files {
		if strings.Contains(file.Path, ".otto-sync") {
			t.Fatal("snapshot captured itself", file.Path)
		}
	}
	next, e := SnapshotFromArchive(second.Value())
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(initial.AllFiles(), next.AllFiles()) {
		t.Fatal("registered Vault export changed its own next snapshot")
	}
	preview, e = transport.Preview(ctx, RepoRequest{repo.Path()})
	if e != nil {
		t.Fatal(e)
	}
	for _, change := range preview.Changes {
		if change.Action != "unchanged" {
			t.Fatal(change)
		}
	}
	if _, e = transport.Export(ctx, ExportRequest{repo.Path(), preview.Token}); e != nil {
		t.Fatal(e)
	}
	target, targetStore, targetData := actualArchiveHost(t)
	restore, e := New(target, repo.options)
	if e != nil {
		t.Fatal(e)
	}
	defer restore.Close()
	request := RestoreRequest{RepoPath: repo.Path(), Conflicts: archive.Abort}
	plan, e := restore.RestorePreview(ctx, request)
	if e != nil || !plan.CanRestore {
		t.Fatal(plan, e)
	}
	request.PreviewToken = plan.PreviewToken
	request.Confirm = true
	result, e := restore.Restore(ctx, request)
	if e != nil || result.RecordsInserted == 0 || result.FilesRestored == 0 {
		t.Fatal(result, e)
	}
	var restoredRoot string
	if e = targetStore.Reader.QueryRow(`SELECT root_path FROM vaults WHERE id=400`).Scan(&restoredRoot); e != nil || !strings.HasPrefix(restoredRoot, filepath.Join(targetData, "restored")) {
		t.Fatal(restoredRoot, e)
	}
	got, e := os.ReadFile(filepath.Join(restoredRoot, "guide.md"))
	if e != nil || string(got) != string(document) {
		t.Fatal("restored document differs", string(got), e)
	}
	transport.Close()
	if _, e = transport.Preview(ctx, RepoRequest{repo.Path()}); e == nil {
		t.Fatal("closed transport reused")
	}
	if e = store.Reader.PingContext(ctx); e != nil {
		t.Fatal("transport closed borrowed host Store", e)
	}
	if _, e = source.BuildSnapshot(ctx, archive.SnapshotOptions{IncludeFiles: false}); e != nil {
		t.Fatal("transport closed borrowed archive host", e)
	}
}
