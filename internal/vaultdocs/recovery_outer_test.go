package vaultdocs

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSourceBootRecoveryUsesActualVaultAndToleratesMissingMetadata(t *testing.T) {
	s, _ := runReadFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	id, e := s.vault.Store().CreateVault(ctx, "ws1", "Recover", root, false)
	if e != nil {
		t.Fatal(e)
	}
	v := recoveryRun()
	v.VaultID = id
	draft := filepath.Join(root, "_drafts", "docs-run-run-1234", "agent-1", "a.md")
	if e = os.MkdirAll(filepath.Dir(draft), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(draft, []byte("# Draft\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = s.vault.Scan(ctx, id); e != nil {
		t.Fatal(e)
	}
	if e = s.repo.Upsert(ctx, RunToRow(v)); e != nil {
		t.Fatal(e)
	}
	missing := cloneRun(v)
	missing.ID = "missing-vault"
	missing.VaultID = 999999
	if e = s.repo.Upsert(ctx, RunToRow(missing)); e != nil {
		t.Fatal(e)
	}
	broken := RunToRow(v)
	broken.ID = "broken-payload"
	broken.Payload = "{"
	broken.State = "reviewing"
	if e = s.repo.Upsert(ctx, broken); e != nil {
		t.Fatal(e)
	}
	if e = s.repo.RecoverInterrupted(ctx, s.vault); e != nil {
		t.Fatal(e)
	}
	for _, runID := range []string{v.ID, missing.ID, broken.ID} {
		row, e := s.repo.Get(ctx, runID)
		if e != nil || row == nil || row.State != "interrupted" {
			t.Fatal(row, e)
		}
	}
	if _, e = os.Stat(draft); !os.IsNotExist(e) {
		t.Fatal("orphan source still visible", e)
	}
	if b, e := os.ReadFile(filepath.Join(root, ".trash/docs-run-run-1234/agent-1/a.md")); e != nil || string(b) != "# Draft\n" {
		t.Fatal(string(b), e)
	}
	if e = s.vault.Scan(ctx, id); e != nil {
		t.Fatal(e)
	}
	notes, e := s.vault.Store().AllNotes(ctx, id)
	if e != nil || len(notes) != 0 {
		t.Fatal("rescan retained trashed draft", notes, e)
	}
	if e = s.repo.RecoverInterrupted(ctx, s.vault); e != nil {
		t.Fatal("repeat sweep not idempotent", e)
	}
}
