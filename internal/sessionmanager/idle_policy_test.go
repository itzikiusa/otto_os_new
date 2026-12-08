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
	"otto/internal/workspaces"
)

// This runtime assertion deliberately permits a baseline build: absence of the
// real policy is a behavioral RED, not a compiler-error completion proxy.
type idlePolicySweep interface {
	SuspendIdleUnattached(context.Context) (int, error)
}
type idlePolicySettings map[string]any

func (s idlePolicySettings) Get(_ context.Context, key string) (any, error) { return s[key], nil }
func idlePolicyRun(t *testing.T, m *Manager) int {
	t.Helper()
	sweep, ok := any(m).(idlePolicySweep)
	if !ok {
		t.Fatal("live session manager has no idle/unattached reclamation sweep")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	n, err := sweep.SuspendIdleUnattached(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
func idlePolicyChild(t *testing.T, m *Manager, ws workspaces.Workspace, kind sessionmodel.Kind, provider, raw string, resumable bool) sessionmodel.Session {
	t.Helper()
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer stopCancel()
		if _, err := m.ShutdownAndRetire(stopCtx); err != nil {
			t.Errorf("owned idle fixture retirement: %v", err)
		}
	})
	row, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: kind, Provider: &provider, Meta: json.RawMessage(raw)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "IFS= read -r value"}, CWD: &ws.RootPath, Env: [][2]string{{"HOME", m.options.Home}}})
	if err != nil {
		t.Fatal(err)
	}
	if resumable {
		if err = m.repo.SetProviderSession(context.Background(), row.ID, "private-idle-"+row.ID); err != nil {
			t.Fatal(err)
		}
	}
	// The source cap test seeds Idle rows, while Create's real observer first
	// marks every newborn handle Working. Complete that initial observation,
	// then seed Idle without weakening the cap's separate Working guard.
	eventually(t, "initial live status observation missing", func() bool {
		current, err := m.repo.Get(context.Background(), row.ID)
		return err == nil && current.Status == sessionmodel.Working
	})
	if err = m.repo.UpdateStatus(context.Background(), row.ID, sessionmodel.Idle); err != nil {
		t.Fatal(err)
	}
	return row
}
func TestIdlePolicyReclaimsEngineAndStampsActualIdleReason(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Settings = idlePolicySettings{"idle_suspend_grace_secs": 0, "max_live_agent_sessions": 0}
	row := idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{"source":"review"}`, true)
	if n := idlePolicyRun(t, m); n != 1 {
		t.Fatalf("freed=%d want 1", n)
	}
	got, err := repo.Get(context.Background(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.IsLive(row.ID) || got.Status != sessionmodel.Reconnectable {
		t.Fatalf("live=%v status=%s", m.IsLive(row.ID), got.Status)
	}
	var stamp struct{ Reason, At string }
	if err = json.Unmarshal(metadata(got.Meta)["suspended"], &stamp); err != nil {
		t.Fatal(err)
	}
	if stamp.Reason != "idle" || stamp.At == "" {
		t.Fatalf("wrong reclamation stamp: %+v", stamp)
	}
	if n := idlePolicyRun(t, m); n != 0 {
		t.Fatalf("second sweep reclaimed absent handle: %d", n)
	}
}
func TestIdlePolicyPreservesUserAndWorkHolds(t *testing.T) {
	for _, name := range []string{"manual default", "manual disabled", "pin", "terminal viewer", "chat viewer", "engine turn", "fresh transcript turn", "foreground nonresumable", "background not yet reap age", "raw shell", "connection"} {
		t.Run(name, func(t *testing.T) {
			m, _, _, ws := fixture(t)
			m.options.Settings = idlePolicySettings{"idle_suspend_grace_secs": 0, "manual_idle_suspend_secs": 1, "max_live_agent_sessions": 0}
			kind, provider, raw, resumable := sessionmodel.Agent, "claude", `{"source":"review"}`, true
			switch name {
			case "manual default":
				raw = `{}`
				delete(m.options.Settings.(idlePolicySettings), "manual_idle_suspend_secs")
			case "manual disabled":
				raw = `{"work":{"origin":"manual"}}`
				m.options.Settings.(idlePolicySettings)["manual_idle_suspend_secs"] = 0
			case "pin":
				raw = `{"source":"review","keep_alive":true}`
			case "foreground nonresumable":
				raw = `{}`
				resumable = false
			case "background not yet reap age":
				resumable = false
			case "raw shell":
				provider = "shell"
				raw = `{}`
				resumable = false
			case "connection":
				kind = sessionmodel.Connection
				resumable = false
			}
			row := idlePolicyChild(t, m, ws, kind, provider, raw, resumable)
			switch name {
			case "terminal viewer":
				g := m.Attach(row.ID)
				defer g.Close()
			case "chat viewer":
				m.NoteView(row.ID)
			case "engine turn":
				g := m.HoldForTurn(row.ID)
				defer g.Close()
			case "fresh transcript turn":
				fresh, err := m.repo.Get(context.Background(), row.ID)
				if err != nil {
					t.Fatal(err)
				}
				cwd, err := filepath.EvalSymlinks(row.CWD)
				if err != nil {
					t.Fatal(err)
				}
				roots := m.TranscriptRootsFor(fresh)
				target := roots.ClaudeSessionFile(cwd, *fresh.ProviderSessionID)
				if target == nil {
					t.Fatal("private Claude roots missing")
				}
				path := *target
				if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"still doing work\"}}\n"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := m.repo.SetTranscriptPath(context.Background(), row.ID, path); err != nil {
					t.Fatal(err)
				}
			}
			if n := idlePolicyRun(t, m); n != 0 {
				t.Fatalf("%s freed=%d", name, n)
			}
			if !m.IsLive(row.ID) {
				t.Fatalf("%s lost live work", name)
			}
		})
	}
}
func TestIdlePolicySoftCapUsesLRUAndPreservesWatched(t *testing.T) {
	m, repo, _, ws := fixture(t)
	m.options.Settings = idlePolicySettings{"idle_suspend_grace_secs": 0, "manual_idle_suspend_secs": 0, "max_live_agent_sessions": 2}
	rows := make([]sessionmodel.Session, 4)
	for i := range rows {
		rows[i] = idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{}`, true)
	}
	// All manual sessions are protected from the ordinary sweep. The cap must
	// still reclaim only two LRU resumable agents; the attached oldest is held.
	oldest := time.Now().Add(-time.Hour)
	m.mu.Lock()
	for i, row := range rows {
		m.sessions[row.ID].touched = oldest.Add(time.Duration(i) * time.Minute)
	}
	m.mu.Unlock()
	guard := m.Attach(rows[0].ID)
	defer guard.Close()
	if n := idlePolicyRun(t, m); n != 2 {
		t.Fatalf("freed=%d want exact excess 2", n)
	}
	for i, row := range rows {
		wantLive := i == 0 || i == 3
		if m.IsLive(row.ID) != wantLive {
			t.Fatalf("row[%d] live=%v want=%v", i, m.IsLive(row.ID), wantLive)
		}
		if !wantLive {
			got, err := repo.Get(context.Background(), row.ID)
			if err != nil {
				t.Fatal(err)
			}
			var stamp struct{ Reason string }
			if err = json.Unmarshal(metadata(got.Meta)["suspended"], &stamp); err != nil {
				t.Fatal(err)
			}
			if got.Status != sessionmodel.Reconnectable || stamp.Reason != "cap" {
				t.Fatalf("row[%d] status=%s stamp=%+v", i, got.Status, stamp)
			}
		}
	}
	if n := idlePolicyRun(t, m); n != 0 {
		t.Fatalf("cap second sweep=%d", n)
	}
}
func TestIdlePolicyCapIsSoftAndDoesNotCountRawShellsOrConnections(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.Settings = idlePolicySettings{"idle_suspend_grace_secs": 0, "manual_idle_suspend_secs": 0, "max_live_agent_sessions": 1}
	held := []sessionmodel.Session{
		idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{"keep_alive":true}`, true),
		idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{}`, true),
		idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{}`, false),
		idlePolicyChild(t, m, ws, sessionmodel.Agent, "shell", `{}`, false),
		idlePolicyChild(t, m, ws, sessionmodel.Connection, "fixture-connection", `{}`, false),
	}
	guard := m.HoldForTurn(held[1].ID)
	defer guard.Close()
	if n := idlePolicyRun(t, m); n != 0 {
		t.Fatalf("all sessions held, cap must remain exceeded: freed=%d", n)
	}
	for _, row := range held {
		if !m.IsLive(row.ID) {
			t.Fatalf("soft cap discarded protected %s/%s", row.Kind, row.Provider)
		}
	}
}
