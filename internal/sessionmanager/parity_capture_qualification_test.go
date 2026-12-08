package sessionmanager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
)

func parityCaptureFixture(t *testing.T) (*Manager, *sessionsrepo.Repo, workspaces.Workspace, string) {
	t.Helper()
	m, repo, _, ws := fixture(t)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := m.ShutdownAndRetire(ctx); err != nil {
			t.Errorf("owned child retirement: %v", err)
		}
	})
	root := t.TempDir()
	codexHome := filepath.Join(root, "codex-home")
	codex := filepath.Join(codexHome, "sessions")
	if err := os.MkdirAll(codex, 0700); err != nil {
		t.Fatal(err)
	}
	m.runtimeEnvironment = &RuntimeEnvironment{E2E: "0", TranscriptRoots: filepath.Join(root, "claude") + ":" + codex, CodexHome: &codexHome}
	return m, repo, ws, codex
}
func parityCaptureChild(t *testing.T, m *Manager, ws workspaces.Workspace, provider string) sessionmodel.Session {
	t.Helper()
	row, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "printf 'ready\\n'; while IFS= read -r line; do :; done"}, CWD: &ws.RootPath})
	if err != nil {
		t.Fatal(err)
	}
	return row
}
func parityWriteRollout(t *testing.T, root, cwd, sid, prompt, source string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	header, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": real, "session_id": sid, "originator": "codex-tui", "thread_source": source}})
	message, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "user_message", "message": prompt}})
	path := filepath.Join(root, "rollout-2026-10-26-"+sid+".jsonl")
	if err := os.WriteFile(path, append(append(header, '\n'), append(message, '\n')...), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func parityWaitCaptured(t *testing.T, repo *sessionsrepo.Repo, id, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		row, err := repo.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if row.ProviderSessionID != nil && *row.ProviderSessionID == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("capture %s: got=%v want=%s", id, row.ProviderSessionID, want)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
func parityRequireUncaptured(t *testing.T, repo *sessionsrepo.Repo, id string) {
	t.Helper()
	row, err := repo.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if row.ProviderSessionID != nil {
		t.Fatalf("captured without this generation's first input: %s", *row.ProviderSessionID)
	}
}

func TestParityAgyFirstInputCapturesMappedConversation(t *testing.T) {
	m, repo, ws, _ := parityCaptureFixture(t)
	row := parityCaptureChild(t, m, ws, "agy")
	real, err := filepath.EvalSymlinks(ws.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(m.options.Home, ".gemini", "antigravity-cli")
	for _, dir := range []string{"cache", "conversations"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	sid := "b18686aa-809b-4e56-90ff-6e533408b559"
	raw, _ := json.Marshal(map[string]string{real: sid})
	if err := os.WriteFile(filepath.Join(root, "cache", "last_conversations.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "conversations", sid+".pb"), []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(650 * time.Millisecond)
	parityRequireUncaptured(t, repo, row.ID)
	if err := m.Input(context.Background(), row.ID, []byte("private agy prompt\r")); err != nil {
		t.Fatal(err)
	}
	parityWaitCaptured(t, repo, row.ID, sid)
}

func TestParityConcurrentSameCwdCapturesFollowOwnPrompt(t *testing.T) {
	m, repo, ws, root := parityCaptureFixture(t)
	first := parityCaptureChild(t, m, ws, "codex")
	second := parityCaptureChild(t, m, ws, "codex")
	sidA := "a18686aa-809b-4e56-90ff-6e533408b559"
	sidB := "b18686aa-809b-4e56-90ff-6e533408b559"
	promptA := "alpha private owned first conversation"
	promptB := "bravo private owned second conversation"
	parityWriteRollout(t, root, ws.RootPath, sidA, promptA, "user")
	parityWriteRollout(t, root, ws.RootPath, sidB, promptB, "user")
	parityWriteRollout(t, root, ws.RootPath, "c18686aa-809b-4e56-90ff-6e533408b559", promptA, "subagent")
	time.Sleep(650 * time.Millisecond)
	parityRequireUncaptured(t, repo, first.ID)
	parityRequireUncaptured(t, repo, second.ID)
	// Feed in reverse creation order. Claiming by spawn order or oldest file
	// would cross-wire these rows; the prompts provide the source arbitration.
	if err := m.Input(context.Background(), second.ID, []byte(promptB+"\r")); err != nil {
		t.Fatal(err)
	}
	if err := m.Input(context.Background(), first.ID, []byte(promptA+"\r")); err != nil {
		t.Fatal(err)
	}
	parityWaitCaptured(t, repo, first.ID, sidA)
	parityWaitCaptured(t, repo, second.ID, sidB)
}

func TestParityReplacedGenerationCannotCaptureBeforeReplacementInput(t *testing.T) {
	m, repo, ws, root := parityCaptureFixture(t)
	row := parityCaptureChild(t, m, ws, "codex")
	if err := m.Input(context.Background(), row.ID, []byte("old generation private prompt\r")); err != nil {
		t.Fatal(err)
	}
	old := m.LiveHandle(row.ID)
	if err := m.Suspend(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	_, err := m.Restart(context.Background(), row.ID, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "printf 'replacement-ready\\n'; while IFS= read -r line; do :; done"}, CWD: &ws.RootPath})
	if err != nil {
		t.Fatal(err)
	}
	current := m.LiveHandle(row.ID)
	if current == nil || current == old {
		t.Fatal("replacement fixture was not installed")
	}
	oldPath := parityWriteRollout(t, root, ws.RootPath, "a18686aa-809b-4e56-90ff-6e533408b559", "old generation private prompt", "user")
	time.Sleep(700 * time.Millisecond)
	parityRequireUncaptured(t, repo, row.ID)
	// Put the previous generation's artifact outside the source first-input
	// floor. The replacement can claim only its new fresh conversation.
	stale := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(oldPath, stale, stale); err != nil {
		t.Fatal(err)
	}
	if err := m.Input(context.Background(), row.ID, []byte("new generation private prompt\r")); err != nil {
		t.Fatal(err)
	}
	sid := "b18686aa-809b-4e56-90ff-6e533408b559"
	parityWriteRollout(t, root, ws.RootPath, sid, "new generation private prompt", "user")
	parityWaitCaptured(t, repo, row.ID, sid)
}

func TestParityClosedOwnerCannotClaimLaterRollout(t *testing.T) {
	m, repo, ws, root := parityCaptureFixture(t)
	row := parityCaptureChild(t, m, ws, "codex")
	if err := m.Input(context.Background(), row.ID, []byte("exited generation private prompt\r")); err != nil {
		t.Fatal(err)
	}
	handle := m.LiveHandle(row.ID)
	if err := handle.Kill(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := handle.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ShutdownAndRetire(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for m.IsLive(row.ID) {
		if time.Now().After(deadline) {
			t.Fatal("exited child remained installed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	parityWriteRollout(t, root, ws.RootPath, "a18686aa-809b-4e56-90ff-6e533408b559", "exited generation private prompt", "user")
	time.Sleep(700 * time.Millisecond)
	parityRequireUncaptured(t, repo, row.ID)
}
