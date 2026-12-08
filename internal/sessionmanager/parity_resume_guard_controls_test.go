package sessionmanager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/meta"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

func parityGuardControlFixture(t *testing.T) (*Manager, sessionmodel.Session, string) {
	t.Helper()
	m, repo, ws, root := parityCaptureFixture(t)
	program := filepath.Join(t.TempDir(), "private-guard-provider")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf 'spawned\\n' > \"$HOME/guard-control-spawn\"\nwhile IFS= read -r line; do :; done\n"), 0700); err != nil {
		t.Fatal(err)
	}
	m.providers.Reload(map[string]meta.ProviderOverride{"codex": {Cmd: program, Args: []string{}, ResumeArgs: []string{"resume", "{sid}"}}})
	sid := "a18686aa-809b-4e56-90ff-6e533408b559"
	row, err := repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "codex", Title: "private guard control", CWD: ws.RootPath, ProviderSessionID: &sid, CreatedBy: "owner", Meta: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	parityWriteRollout(t, root, ws.RootPath, sid, "private stable conversation", "user")
	return m, row, filepath.Join(m.options.Home, "guard-control-spawn")
}

func TestParityCodexCanceledForkGuardWaitDoesNotSpawn(t *testing.T) {
	m, row, marker := parityGuardControlFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := m.EnsureLive(ctx, row.ID)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled settle returned %v, expected context deadline", err)
	}
	if m.IsLive(row.ID) {
		t.Fatal("canceled settle installed a provider process")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("provider spawned despite canceled settle: %v", err)
	}
}

func TestParityCodexInactiveRolloutAllowsConversationResume(t *testing.T) {
	m, row, marker := parityGuardControlFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.EnsureLive(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	if !m.IsLive(row.ID) {
		t.Fatal("unchanged rollout did not resume")
	}
	eventually(t, "unchanged rollout never executed its actual provider fixture", func() bool { raw, err := os.ReadFile(marker); return err == nil && string(raw) == "spawned\n" })
	actual, err := m.Get(ctx, row.ID)
	if err != nil || actual.ProviderSessionID == nil || *actual.ProviderSessionID != *row.ProviderSessionID {
		t.Fatalf("resume changed conversation identity: %v %v", actual.ProviderSessionID, err)
	}
}
