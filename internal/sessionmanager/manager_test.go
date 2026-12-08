package sessionmanager

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
)

// Every process below is an explicit /bin/sh command in a private directory.
// No default provider, login shell, user transcript or user profile is opened.
func fixture(t *testing.T) (*Manager, *sessionsrepo.Repo, *events.Subscription, workspaces.Workspace) {
	t.Helper()
	dir := t.TempDir()
	workdir, home := t.TempDir(), t.TempDir()
	store, err := sessionFeatureFixtures.Clone(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	err = store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		if _, e := tx.Exec("INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('owner','owner','x','Owner',0,'2026-01-01T00:00:00+00:00')"); e != nil {
			return e
		}
		_, e := tx.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Fixture',?,'2026-01-01T00:00:00+00:00')", workdir)
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := sessionsrepo.New(store)
	bus, err := events.NewBus(1024)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	sub := bus.Subscribe()
	t.Cleanup(sub.Close)
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(key string) (string, bool) {
		if key == "SHELL" {
			return "/bin/sh", true
		}
		if key == "HOME" {
			return home, true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	m := New(repo, bus, registry, Options{DataDir: dir, Home: home})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, _, err := m.ShutdownForRestart(ctx); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	})
	return m, repo, sub, workspaces.Workspace{ID: "ws", Name: "Fixture", RootPath: workdir}
}

func shell(t *testing.T, m *Manager, ws workspaces.Workspace, script string) sessionmodel.Session {
	t.Helper()
	provider := "fixture-shell"
	s, err := m.Create(context.Background(), ws, "owner", CreateRequest{
		Kind: sessionmodel.Connection, Provider: &provider, Meta: json.RawMessage(`{"pty_cols":100,"pty_rows":30}`),
	}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", script}, CWD: &ws.RootPath, Env: [][2]string{{"HOME", ws.RootPath}}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func eventually(t *testing.T, what string, test func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if test() {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal(what)
		case <-tick.C:
		}
	}
}

func TestExplicitConnectionShellUsesRealPTYInputResizeAndPersistsExit(t *testing.T) {
	t.Parallel()
	m, repo, sub, ws := fixture(t)
	s := shell(t, m, ws, "printf 'fixture-ready\\n'; IFS= read -r value; printf 'received:%s\\n' \"$value\"; exit 7")
	if s.Provider != "fixture-shell" || s.CWD != ws.RootPath || s.Status != sessionmodel.Running {
		t.Fatalf("created=%+v", s)
	}
	h := m.LiveHandle(s.ID)
	if h == nil || h.PID() <= 0 {
		t.Fatal("session has no actual process")
	}
	if cols, rows := h.Size(); cols != 100 || rows != 30 {
		t.Fatalf("saved grid=%dx%d", cols, rows)
	}
	if err := m.Resize(context.Background(), s.ID, 120, 40); err != nil {
		t.Fatal(err)
	}
	if cols, rows := h.Size(); cols != 120 || rows != 40 {
		t.Fatalf("actual resize=%dx%d", cols, rows)
	}
	if err := m.Input(context.Background(), s.ID, []byte("fixture-input\n")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	code, err := h.Wait(ctx)
	if err != nil || code != 7 {
		t.Fatalf("exit=%d %v", code, err)
	}
	eventually(t, "exit task did not persist status and remove live handle", func() bool {
		row, e := repo.Get(context.Background(), s.ID)
		return e == nil && row.Status == sessionmodel.Exited && !m.IsLive(s.ID)
	})
	select {
	case <-h.OutputClosed():
	case <-ctx.Done():
		t.Fatal("reader did not drain")
	}
	lines := string(h.Scrollback(100))
	if !strings.Contains(lines, "received:fixture-input") {
		t.Fatalf("actual child output=%q", lines)
	}
	seenCreated, seenExited := false, false
	for !seenCreated || !seenExited {
		event, recvErr := sub.Recv(ctx)
		if recvErr != nil {
			t.Fatal(recvErr)
		}
		switch v := event.(type) {
		case events.SessionCreated:
			seenCreated = v.Session.ID == s.ID
		case events.SessionStatus:
			if v.SessionID == s.ID && v.Status == sessionmodel.Exited {
				seenExited = true
			}
		}
	}
}

func TestConnectionWithoutExplicitCommandRefusedBeforePersistence(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	provider := "shell"
	for _, p := range []*string{&provider, nil} {
		_, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Connection, Provider: p}, nil)
		var typed core.Error
		if !errors.As(err, &typed) || typed.Kind != core.Invalid || typed.Detail != "connection sessions are opened via POST /connections/{id}/open" {
			t.Fatalf("provider=%v error=%v", p, err)
		}
	}
	rows, e := repo.ListByWorkspace(context.Background(), ws.ID)
	if e != nil || len(rows) != 0 || m.LiveCount() != 0 {
		t.Fatalf("created after refusal=%+v %v", rows, e)
	}
}

func TestMissingExecutableRollsBackPersistedRowAndNeverFallsBackToShell(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	provider := "fixture-shell"
	_, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Connection, Provider: &provider}, &pty.CommandSpec{Program: filepath.Join(ws.RootPath, "missing-executable"), Args: []string{}, CWD: &ws.RootPath, Env: [][2]string{}})
	if err == nil || !strings.Contains(err.Error(), "spawn ") {
		t.Fatalf("missing command=%v", err)
	}
	rows, e := repo.ListByWorkspace(context.Background(), ws.ID)
	if e != nil || len(rows) != 0 || m.LiveCount() != 0 {
		t.Fatalf("failed spawn leaked row/process: %+v %v", rows, e)
	}
}

func TestSizeAuthorityIsStickyAfterDetachAndFailedClaimCannotUndoNewerOwner(t *testing.T) {
	t.Parallel()
	m, _, _, ws := fixture(t)
	s := shell(t, m, ws, "while IFS= read -r line; do :; done")
	a, b := m.Attach(s.ID), m.Attach(s.ID)
	defer b.Close()
	if a.ConnID() == b.ConnID() || m.AttachedCount(s.ID) != 2 {
		t.Fatal("invalid attachment identities")
	}
	m.NoteInputAuthority(s.ID, a.ConnID())
	if m.MayResize(s.ID, b.ConnID()) {
		t.Fatal("passive viewer resized owner")
	}
	a.Close()
	a.Close()
	if m.AttachedCount(s.ID) != 1 || m.MayResize(s.ID, b.ConnID()) {
		t.Fatal("detaching owner released sticky authority")
	}
	previous := m.ClaimInputAuthority(s.ID, b.ConnID())
	c := m.Attach(s.ID)
	defer c.Close()
	m.NoteInputAuthority(s.ID, c.ConnID())
	m.RevertInputAuthority(s.ID, b.ConnID(), previous)
	if !m.MayResize(s.ID, c.ConnID()) || m.MayResize(s.ID, b.ConnID()) {
		t.Fatal("failed old claim overwrote newer authority")
	}
}

func TestShutdownAllKillsCurrentProcessesAndAllowsLaterAppReopen(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s := shell(t, m, ws, "while IFS= read -r line; do :; done")
	h := m.LiveHandle(s.ID)
	killed, err := m.ShutdownAll(ctx)
	if err != nil || killed != 1 {
		t.Fatalf("shutdown=%d %v", killed, err)
	}
	if _, err = h.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	row, err := repo.Get(ctx, s.ID)
	if err != nil || row.Status != sessionmodel.Exited || m.LiveCount() != 0 {
		t.Fatalf("shutdown state=%+v %v", row, err)
	}
	if killed, err = m.ShutdownAll(ctx); err != nil || killed != 0 {
		t.Fatalf("repeat shutdown=%d %v", killed, err)
	}
	// App close does not terminate a launchd daemon. Source resets admission
	// after this sweep; only shutdown_for_restart leaves it permanently closed.
	next := shell(t, m, ws, "while IFS= read -r line; do :; done")
	if !m.IsLive(next.ID) {
		t.Fatal("app reopen could not start another process")
	}
}
