package sessionmanager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
)

func parityLateFixture(t *testing.T) (*Manager, *sessionsrepo.Repo, workspaces.Workspace, string, string) {
	t.Helper()
	m, repo, ws, root := parityCaptureFixture(t)
	bin := t.TempDir()
	program := filepath.Join(bin, "codex")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$HOME/late-resume-argv\"\nprintf 'ready\\n'\nwhile IFS= read -r line; do :; done\n"), 0700); err != nil {
		t.Fatal(err)
	}
	// Retain the actual built-in registry CapturesSessionID/resume policy. Only
	// executable resolution is scoped to this private fixture through the real
	// context injection seam and final-child-PATH PTY resolver.
	m.options.PreSpawnHook = PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error) {
		return Injection{Env: [][2]string{{"PATH", bin}}}, nil
	})
	return m, repo, ws, root, filepath.Join(m.options.Home, "late-resume-argv")
}
func parityUncapturedRow(t *testing.T, repo *sessionsrepo.Repo, ws workspaces.Workspace, title string) sessionmodel.Session {
	t.Helper()
	row, err := repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "codex", Title: title, CWD: ws.RootPath, CreatedBy: "owner", Meta: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestParityReopenLateCapturesSoleRolloutAndResumesOriginalConversation(t *testing.T) {
	m, repo, ws, root, marker := parityLateFixture(t)
	row := parityUncapturedRow(t, repo, ws, "late own conversation")
	sid := "a18686aa-809b-4e56-90ff-6e533408b559"
	path := parityWriteRollout(t, root, ws.RootPath, sid, "private late first prompt", "user")
	if err := m.EnsureLive(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	actual, err := repo.Get(context.Background(), row.ID)
	if err != nil || actual.ProviderSessionID == nil || *actual.ProviderSessionID != sid {
		t.Fatalf("reopen did not recover own provider ID: %v %v", actual.ProviderSessionID, err)
	}
	persisted, err := repo.TranscriptPath(context.Background(), row.ID)
	if err != nil || persisted == nil || *persisted != path {
		t.Fatalf("late capture path=%v err=%v", persisted, err)
	}
	if !m.IsLive(row.ID) {
		t.Fatal("late-captured conversation remained unreachable")
	}
	eventually(t, "actual private provider never resumed recovered conversation", func() bool {
		raw, err := os.ReadFile(marker)
		args := strings.Split(strings.TrimSpace(string(raw)), "\n")
		return err == nil && len(args) > 1 && args[0] == "resume" && args[len(args)-1] == sid
	})
}

func TestParityReopenLateCaptureRefusesAmbiguousRolloutsWithoutProbe(t *testing.T) {
	m, repo, ws, root, marker := parityLateFixture(t)
	row := parityUncapturedRow(t, repo, ws, "ambiguous conversation")
	parityWriteRollout(t, root, ws.RootPath, "a18686aa-809b-4e56-90ff-6e533408b559", "alpha private conversation", "user")
	parityWriteRollout(t, root, ws.RootPath, "b18686aa-809b-4e56-90ff-6e533408b559", "bravo private conversation", "user")
	if err := m.EnsureLive(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	parityRequireUncaptured(t, repo, row.ID)
	if m.IsLive(row.ID) {
		t.Fatal("ambiguous reopen spawned a guessed conversation")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("ambiguous reopen executed provider: %v", err)
	}
}

func TestParityReopenLateCaptureUsesRetainedOwnPromptAmongMultipleRollouts(t *testing.T) {
	m, repo, ws, root, _ := parityLateFixture(t)
	row := parityUncapturedRow(t, repo, ws, "retained capture probe")
	prompt := "bravo retained own conversation first prompt"
	sid := "b18686aa-809b-4e56-90ff-6e533408b559"
	parityWriteRollout(t, root, ws.RootPath, "a18686aa-809b-4e56-90ff-6e533408b559", "alpha unrelated conversation first prompt", "user")
	parityWriteRollout(t, root, ws.RootPath, sid, prompt, "user")
	// The original background timeout retains this bounded first-input probe for
	// second-chance reopen; no task is running and no provider ID was captured.
	slot := m.slot(row.ID)
	m.mu.Lock()
	slot.capture = &providerCapture{raw: []byte(prompt), first: time.Now().Add(-181 * time.Second), active: false}
	m.mu.Unlock()
	if err := m.EnsureLive(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	actual, err := repo.Get(context.Background(), row.ID)
	if err != nil || actual.ProviderSessionID == nil || *actual.ProviderSessionID != sid {
		t.Fatalf("retained prompt did not recover its own conversation: %v %v", actual.ProviderSessionID, err)
	}
	if !m.IsLive(row.ID) {
		t.Fatal("retained-probe conversation did not resume")
	}
}

func TestParityConcurrentLateReopensCannotClaimSameRollout(t *testing.T) {
	m, repo, ws, root, _ := parityLateFixture(t)
	a := parityUncapturedRow(t, repo, ws, "late contender A")
	b := parityUncapturedRow(t, repo, ws, "late contender B")
	sid := "a18686aa-809b-4e56-90ff-6e533408b559"
	parityWriteRollout(t, root, ws.RootPath, sid, "private sole unclaimed conversation", "user")
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, id := range []string{a.ID, b.ID} {
		wg.Add(1)
		go func(id string) { defer wg.Done(); results <- m.EnsureLive(context.Background(), id) }(id)
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	captured, live := 0, 0
	for _, id := range []string{a.ID, b.ID} {
		row, err := repo.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if row.ProviderSessionID != nil {
			if *row.ProviderSessionID != sid {
				t.Fatal("invented provider ID")
			}
			captured++
		}
		if m.IsLive(id) {
			live++
		}
	}
	if captured != 1 || live != 1 {
		t.Fatalf("one rollout must have one claimant and one resumed child; captured=%d live=%d", captured, live)
	}
}
