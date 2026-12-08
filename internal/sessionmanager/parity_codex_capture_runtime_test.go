package sessionmanager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

// This is a local execution-path regression, not installed-Codex acceptance.
// The real registry still owns codex's CapturesSessionID/ResumeArgs. Only the
// spawned child is explicitly replaced by a private, non-network shell fixture.
func TestParityCodexFirstInputCapturesOwnRolloutBeforeResume(t *testing.T) {
	m, repo, _, ws := fixture(t)
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer stopCancel()
		if _, err := m.ShutdownAndRetire(stopCtx); err != nil {
			t.Errorf("owned fixture retirement: %v", err)
		}
	})
	ctx := context.Background()
	root := t.TempDir()
	codexHome := filepath.Join(root, "codex-home")
	codexRoot := filepath.Join(codexHome, "sessions")
	if err := os.MkdirAll(codexRoot, 0700); err != nil {
		t.Fatal(err)
	}
	m.runtimeEnvironment = &RuntimeEnvironment{E2E: "0", TranscriptRoots: filepath.Join(root, "claude") + ":" + codexRoot, CodexHome: &codexHome}
	provider := "codex"
	row, err := m.Create(ctx, ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "printf 'fixture-ready\\n'; while IFS= read -r line; do :; done"}, CWD: &ws.RootPath})
	if err != nil {
		t.Fatal(err)
	}
	if !m.providers.CapturesSessionID(provider) || row.ProviderSessionID != nil {
		t.Fatal("fixture lost actual provider capture semantics")
	}
	if err := m.Input(ctx, row.ID, []byte("private parity prompt\r")); err != nil {
		t.Fatal(err)
	}
	cwd, err := filepath.EvalSymlinks(ws.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	sid := "a18686aa-809b-4e56-90ff-6e533408b559"
	path := filepath.Join(codexRoot, "rollout-2026-10-26T00-00-00-"+sid+".jsonl")
	first, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": cwd, "originator": "codex-tui", "thread_source": "user", "session_id": sid}})
	content := append(first, []byte("\n{\"type\":\"event_msg\",\"payload\":{\"type\":\"user_message\",\"message\":\"private parity prompt\"}}\n")...)
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	// Source scans begin after 500ms. A five-second local fixture budget allows
	// several source scan passes without exercising its 180-second retry horizon.
	deadline := time.Now().Add(5 * time.Second)
	for {
		actual, err := repo.Get(ctx, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if actual.ProviderSessionID != nil && *actual.ProviderSessionID == sid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("provider-generated conversation never persisted after first input; row provider_session_id=%v, expected %s", actual.ProviderSessionID, sid)
		}
		time.Sleep(25 * time.Millisecond)
	}
	persisted, err := repo.TranscriptPath(ctx, row.ID)
	if err != nil || persisted == nil || *persisted != path {
		t.Fatalf("capture did not persist transcript path: %v %v", persisted, err)
	}
	actual, err := repo.Get(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	spec, err := m.providerCommand(provider, *actual.ProviderSessionID, cwd, true, metadata(actual.Meta))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, arg := range spec.Args {
		if arg == sid {
			found = true
		}
	}
	if len(spec.Args) == 0 || spec.Args[0] != "resume" || !found {
		t.Fatalf("resume lost captured conversation: %#v", spec.Args)
	}
}

// A migrated/captured shell row already has all source resume metadata; the
// shell fixture records bytes instead of executing an actual agent CLI.
func TestParityCapturedShellReopenTypesNestedConversationResume(t *testing.T) {
	m, repo, _, ws := fixture(t)
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer stopCancel()
		if _, err := m.ShutdownAndRetire(stopCtx); err != nil {
			t.Errorf("owned fixture retirement: %v", err)
		}
	})
	ctx := context.Background()
	program := filepath.Join(t.TempDir(), "record-shell-input")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf 'ready\\n'\nwhile IFS= read -r line; do printf '%s\\n' \"$line\" >> \"$HOME/nested-input\"; done\n"), 0700); err != nil {
		t.Fatal(err)
	}
	m.providers.Reload(map[string]meta.ProviderOverride{"shell": {Cmd: program, Args: []string{}}})
	sid := "a18686aa-809b-4e56-90ff-6e533408b559"
	metaBytes, _ := json.Marshal(map[string]any{"nested_provider": "claude", "nested_cwd": ws.RootPath, "nested_pid": 4321})
	row, err := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "shell", Title: "captured terminal", CWD: ws.RootPath, ProviderSessionID: &sid, CreatedBy: "owner", Meta: metaBytes})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.EnsureLive(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	if !m.IsLive(row.ID) {
		t.Fatal("shell failed to reopen")
	}
	expected := "claude --resume '" + sid + "'\n"
	deadline := time.Now().Add(5 * time.Second)
	for {
		input, err := os.ReadFile(filepath.Join(m.options.Home, "nested-input"))
		if err == nil && string(input) == expected {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("reopened shell never received source nested resume; got=%q read=%v expected=%q", input, err, expected)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
