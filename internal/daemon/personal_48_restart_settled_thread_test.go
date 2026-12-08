package daemon

import (
	"context"
	"encoding/json"
	"net"
	"otto/internal/access"
	"otto/internal/assistantrepo"
	"otto/internal/personalagentsrepo"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

// TestIntegratedPersonalAgentRestartReapsRunningAndSettledThreadAsleep verifies
// the Personal Agent & Assistant restart continuation contract on latest Wails
// Go source:
//   - a Personal Agent run left in status='running' across daemon restart is
//     reaped to status='error' ('interrupted by daemon restart') by Recover();
//   - an Assistant thread whose session settled to Exited or survived only in
//     SQLite across restart always reports status='asleep' (never active/idle).
func TestIntegratedPersonalAgentRestartReapsRunningAndSettledThreadAsleep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.db")
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	openApp := func() (*state.Store, *application) {
		store, err := state.Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		opts := privateFixtureFacts(t)
		opts.apiOrigin = "http://" + listener.Addr().String()
		opts.Kubernetes = privateKubernetesAdapters(t, opts.Home)
		opts.Usage = privateUsageAdapters(opts.Home)
		app, err := newApplication(ctx, store, opts)
		if err != nil {
			store.Close()
			t.Fatal(err)
		}
		return store, app
	}

	store1, app1 := openApp()
	f1 := &bootFixture{app: app1, store: store1}
	owner, token := seedAccount(t, f1, "p48-owner", false)
	ws, err := workspaces.New(store1).Create(ctx, "P48 Restart WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(store1).SetMember(ctx, ws.ID, owner.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	if err := access.NewGrantsRepo(store1).SetGrants(ctx, owner.ID, []access.Grant{
		{Feature: access.Agents, Capability: access.Edit},
		{Feature: access.ScheduledTasks, Capability: access.Edit},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Seed a Personal Agent + an in-flight 'running' run row before shutdown.
	w := call(t, app1.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/personal-agents", `{"name":"P48 Restart Agent","provider":"codex","delivery":{"type":"none"},"enabled":true}`, token, nil)
	status(t, w, 200)
	var agent personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	inFlight, err := personalagentsrepo.New(store1).CreateRun(ctx, personalagentsrepo.NewAgentRun{
		AgentID:     agent.ID,
		WorkspaceID: ws.ID,
		Trigger:     "manual",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Create an Assistant thread and bind it to a settled ('exited') session row.
	w = call(t, app1.handler, "POST", "/api/v1/assistant/threads", `{"title":"P48 Settled Thread","provider":"claude"}`, token, nil)
	status(t, w, 200)
	var thread assistantrepo.Thread
	if err := json.Unmarshal(w.Body.Bytes(), &thread); err != nil {
		t.Fatal(err)
	}
	settledSessionID := "sess-p48-settled"
	if _, err := store1.Writer.ExecContext(ctx, `INSERT INTO sessions(id,workspace_id,kind,provider,title,cwd,status,created_by,created_at,last_active_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		settledSessionID, ws.ID, string(sessionmodel.Agent), "claude", "Settled", ws.RootPath, string(sessionmodel.Exited), owner.ID, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := store1.Writer.ExecContext(ctx, `UPDATE assistant_threads SET session_id=? WHERE id=?`, settledSessionID, thread.ID); err != nil {
		t.Fatal(err)
	}

	// Verify before restart that settled Exited session reports status='asleep'.
	w = call(t, app1.handler, "GET", "/api/v1/assistant/threads/"+thread.ID, "", token, nil)
	status(t, w, 200)
	var beforeRestart assistantrepo.Thread
	if err := json.Unmarshal(w.Body.Bytes(), &beforeRestart); err != nil {
		t.Fatal(err)
	}
	if beforeRestart.Status != "asleep" {
		t.Fatalf("settled Exited thread reported active status %q before restart", beforeRestart.Status)
	}

	// 3. Full daemon restart + Recover(): interrupted PA run reaped, thread remains asleep.
	app1.Close()
	store1.Close()

	store2, app2 := openApp()
	t.Cleanup(func() {
		app2.Close()
		store2.Close()
	})
	if err := app2.personalAssistant.Recover(ctx); err != nil {
		t.Fatal(err)
	}

	w = call(t, app2.handler, "GET", "/api/v1/personal-agents/"+agent.ID+"/runs", "", token, nil)
	status(t, w, 200)
	var runs []personalagentsrepo.PersonalAgentRun
	if err := json.Unmarshal(w.Body.Bytes(), &runs); err != nil || len(runs) != 1 {
		t.Fatalf("runs after restart: %v (%s)", err, w.Body.String())
	}
	if runs[0].ID != inFlight.ID || runs[0].Status != "error" || runs[0].Error == nil || !strings.Contains(*runs[0].Error, "interrupted by daemon restart") {
		t.Fatalf("interrupted PA run not reaped on restart: %+v", runs[0])
	}

	w = call(t, app2.handler, "GET", "/api/v1/assistant/threads/"+thread.ID, "", token, nil)
	status(t, w, 200)
	var afterRestart assistantrepo.Thread
	if err := json.Unmarshal(w.Body.Bytes(), &afterRestart); err != nil {
		t.Fatal(err)
	}
	if afterRestart.Status != "asleep" || afterRestart.SessionID == nil || *afterRestart.SessionID != settledSessionID {
		t.Fatalf("thread state after restart unexpected: %+v", afterRestart)
	}
}
