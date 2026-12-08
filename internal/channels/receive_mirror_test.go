package channels

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mirrorFixture(t *testing.T) (*Mirror, *sessionmanager.Manager, *sessionsrepo.Repo) {
	t.Helper()
	home, dir := t.TempDir(), t.TempDir()
	store, e := state.Open(context.Background(), filepath.Join(dir, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,created_at)VALUES('u','u','','2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('ws','ws','/private','2026-01-01T00:00:00Z')`} {
		if _, e = store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	repo := sessionsrepo.New(store)
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	reg := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(repo, bus, reg, sessionmanager.Options{DataDir: dir, Home: home})
	t.Cleanup(func() {
		ctx, c := context.WithTimeout(context.Background(), time.Second)
		defer c()
		_, _, e := manager.ShutdownForRestart(ctx)
		if e != nil {
			t.Error(e)
		}
	})
	m, e := NewMirror(MirrorOptions{Manager: manager, Lifecycle: context.Background(), Home: &home, DataDir: &dir, TempRoots: []string{}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, c := context.WithTimeout(context.Background(), time.Second)
		defer c()
		if e := m.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	return m, manager, repo
}
func TestSourceMirrorAttachAfterCancelReplacesDyingTailer(t *testing.T) {
	m, _, _ := mirrorFixture(t)
	a := telegramAt("fixture", "http://127.0.0.1:1", &http.Client{}, &http.Client{})
	if e := m.Attach(context.Background(), "unknown", a, "c", nil, false); e != nil {
		t.Fatal(e)
	}
	m.mu.Lock()
	first := m.entries["unknown"]
	m.mu.Unlock()
	m.Cancel("unknown")
	if e := m.Attach(context.Background(), "unknown", a, "next", nil, false); e != nil {
		t.Fatal(e)
	}
	m.mu.Lock()
	second := m.entries["unknown"]
	m.mu.Unlock()
	if first == second {
		t.Fatal("canceled entry reused")
	}
	select {
	case <-first.done:
	case <-time.After(time.Second):
		t.Fatal("old tailer alive")
	}
	m.mu.Lock()
	current := m.entries["unknown"]
	m.mu.Unlock()
	if current != second || second.ctx.Err() != nil {
		t.Fatal("old tailer removed replacement")
	}
	m.Cancel("unknown")
}
func TestSourceMirrorActualManagerTranscriptAndPrivateDelivery(t *testing.T) {
	m, manager, repo := mirrorFixture(t)
	cwd := t.TempDir()
	psid := "private-transcript-id"
	row, e := repo.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "ws", Kind: sessionmodel.Agent, Provider: "claude", Title: "fixture", CWD: cwd, ProviderSessionID: &psid, CreatedBy: "u", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	path := manager.TranscriptRootsFor(row).ClaudeSessionFile(cwd, psid)
	if path == nil {
		t.Fatal("path")
	}
	if e = os.MkdirAll(filepath.Dir(*path), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(*path, nil, 0600); e != nil {
		t.Fatal(e)
	}
	seen := make(chan string, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "sendChatAction") {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
			return
		}
		if !strings.HasSuffix(r.URL.Path, "sendMessage") && !strings.HasSuffix(r.URL.Path, "editMessageText") {
			t.Error(r.URL.Path)
		}
		var v map[string]any
		_ = json.NewDecoder(r.Body).Decode(&v)
		text, _ := v["text"].(string)
		seen <- text
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 1, "chat": map[string]any{"id": 1}}})
	}))
	defer server.Close()
	a := telegramAt("fixture", server.URL, server.Client(), server.Client())
	if e = m.Attach(context.Background(), row.ID, a, "c", nil, false); e != nil {
		t.Fatal(e)
	}
	select {
	case <-seen:
	case <-time.After(time.Second):
		t.Fatal("no actual feed")
	}
	raw, _ := json.Marshal(map[string]any{"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "actual private answer"}}}})
	f, e := os.OpenFile(*path, os.O_APPEND|os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.Write(append(raw, '\n'))
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case text := <-seen:
			if text == "actual private answer" {
				if e = m.WaitTurnDone(context.Background(), row.ID, time.Second); e != nil {
					t.Fatal(e)
				}
				return
			}
		case <-deadline:
			t.Fatal("final not actually delivered")
		}
	}
}

func TestSourceMirrorTurnHoldFinalStopAndCap(t *testing.T) {
	m, _, _ := mirrorFixture(t)
	a := telegramAt("fixture", "http://127.0.0.1:1", &http.Client{}, &http.Client{})
	if e := m.Attach(context.Background(), "unknown", a, "c", nil, false); e != nil {
		t.Fatal(e)
	}
	waited := make(chan error, 1)
	go func() { waited <- m.WaitTurnDone(context.Background(), "unknown", 5*time.Second) }()
	select {
	case <-waited:
		t.Fatal("released while turn live")
	case <-time.After(100 * time.Millisecond):
	}
	m.mu.Lock()
	entry := m.entries["unknown"]
	m.mu.Unlock()
	entry.setLive(false)
	select {
	case e := <-waited:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("not released by final")
	}
	m.BeginTurn("unknown")
	started := time.Now()
	if e := m.WaitTurnDone(context.Background(), "unknown", 150*time.Millisecond); e != nil {
		t.Fatal(e)
	}
	if time.Since(started) < 150*time.Millisecond {
		t.Fatal("cap shortened")
	}
	go func() { waited <- m.WaitTurnDone(context.Background(), "unknown", 5*time.Second) }()
	m.Cancel("unknown")
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("canceled tailer retained turn")
	}
}
func TestMirrorCloseRetainsAdmittedOwnershipAcrossCallerTimeout(t *testing.T) {
	m, _, _ := mirrorFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	m.spawn(func(context.Context) { close(entered); <-release })
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e := m.Close(ctx); e != context.DeadlineExceeded {
		t.Fatal(e)
	}
	select {
	case <-m.done:
		t.Fatal("owner done before admitted task joined")
	default:
	}
	close(release)
	if e := m.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := m.Attach(context.Background(), "new", telegramAt("fixture", "http://127.0.0.1:1", &http.Client{}, &http.Client{}), "c", nil, false); e == nil {
		t.Fatal("admission after close")
	}
}
