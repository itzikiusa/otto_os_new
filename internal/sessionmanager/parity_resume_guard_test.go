package sessionmanager

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/meta"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

func TestParityCodexReopenRefusesRolloutActivelyWrittenByAnotherProcess(t *testing.T) {
	m, repo, ws, root := parityCaptureFixture(t)
	program := filepath.Join(t.TempDir(), "record-fork-spawn")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf 'spawned\\n' > \"$HOME/fork-spawn\"\nwhile IFS= read -r line; do :; done\n"), 0700); err != nil {
		t.Fatal(err)
	}
	m.providers.Reload(map[string]meta.ProviderOverride{"codex": {Cmd: program, Args: []string{}, ResumeArgs: []string{"resume", "{sid}"}}})
	sid := "a18686aa-809b-4e56-90ff-6e533408b559"
	row, err := repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "codex", Title: "private fork guard", CWD: ws.RootPath, ProviderSessionID: &sid, CreatedBy: "owner", Meta: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	path := parityWriteRollout(t, root, ws.RootPath, sid, "private active external writer", "user")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		defer f.Close()
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				_, _ = f.WriteString("\n")
			}
		}
	}()
	defer func() { close(stop); <-joined }()
	err = m.EnsureLive(context.Background(), row.ID)
	requireAuthorityError(t, err, core.Conflict, "codex conversation is active in another process; refusing to resume a fork of it")
	if m.IsLive(row.ID) {
		t.Fatal("active conversation fork installed a replacement process")
	}
	if _, err := os.Stat(filepath.Join(m.options.Home, "fork-spawn")); !os.IsNotExist(err) {
		t.Fatalf("fork guard spawned the provider before refusal: %v", err)
	}
}
