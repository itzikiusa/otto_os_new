package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/apiclient"
	"otto/internal/events"
	"otto/internal/secrets"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPIRequestSourceLegacyAndExplicitBodyShapes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ raw, method, mode, body string }{
		{`{"url":"https://example.invalid","headers":{"X-Test":"yes","Ignore":1},"body":"text"}`, "GET", "json", `"text"`},
		{`{"url":"https://example.invalid","body_mode":"raw","body":"text","auth":{"type":"bearer","token":"synthetic"}}`, "GET", "raw", "text"},
		{`{"url":"https://example.invalid"}`, "GET", "none", ""},
		{`{"url":"https://example.invalid","body":null}`, "GET", "none", ""},
		{`{"url":"https://example.invalid","body":""}`, "GET", "json", `""`},
	} {
		req, e := ParseAPIRequest(json.RawMessage(tc.raw))
		if e != nil || req.Method != tc.method || req.BodyMode != tc.mode || req.Body != tc.body {
			t.Fatal(tc, req, e)
		}
		if strings.Contains(tc.raw, `"X-Test"`) {
			rows, ok := req.Headers.([]any)
			if !ok || len(rows) != 1 {
				t.Fatal(req.Headers)
			}
		}
	}
	for _, tc := range []struct{ raw, expected string }{
		{`[]`, "api_run: parameters must be an object"},
		{`{"url":"x","method":null}`, "api_run: invalid type: null, expected a string"},
		{`{"url":"x","timeout_ms":-1}`, "api_run: invalid value: integer `-1`, expected u64"},
		{`{"url":"x","body_mode":null}`, "api_run: invalid type: null, expected a string"},
	} {
		_, e := ParseAPIRequest(json.RawMessage(tc.raw))
		if e == nil || !strings.Contains(e.Error(), tc.expected) {
			t.Fatal(tc.raw, e)
		}
	}
}
func actualWorkflowAPI(t *testing.T, s *Service, store *Store) (*apiclient.Executor, secrets.SecretStore) {
	t.Helper()
	ctx := context.Background()
	if e := store.db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT OR REPLACE INTO workspace_members(workspace_id,user_id,role) VALUES('w','u','editor'); UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id='w'`)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	owned := secrets.NewFileStore(t.TempDir())
	executor, e := apiclient.NewExecutor(apiclient.NewRepository(store.db), owned, s.o.Events)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		s.Close()
		if e := executor.Close(); e != nil {
			t.Error(e)
		}
	})
	s.o.API = executor
	return executor, owned
}
func TestAPINodeActualExecutorEnvironmentHistoryAndActingUser(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	_, owned := actualWorkflowAPI(t, s, store)
	var sends atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || string(raw) != `{"value":"from-env"}` || r.Header.Get("X-Fixture") != "yes" {
			t.Error(r.Method, string(raw), r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(409)
		io.WriteString(w, `{"real":true}`)
	}))
	defer peer.Close()
	repo := apiclient.NewRepository(store.db)
	env, e := repo.SaveEnvironment(context.Background(), "w", "", apiclient.UpsertEnvironment{Name: "private", Variables: map[string]any{"endpoint": peer.URL, "value": "from-env"}}, owned)
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.ActivateEnvironment(context.Background(), "w", env.ID); e != nil {
		t.Fatal(e)
	}
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "api", Kind: "api_run", Params: json.RawMessage(`{"url":"{{endpoint}}","method":"POST","headers":{"X-Fixture":"yes"},"body":{"value":"{{value}}"}}`)}}})
	got := awaitWorkflow(t, store, run.ID)
	if got.Status != RunSuccess || string(got.Nodes[0].Output) != `{"status":409,"body":{"real":true},"truncated":false,"too_large":false}` || sends.Load() != 1 {
		t.Fatal(got.Status, string(got.Nodes[0].Output), got.Nodes[0].Error, sends.Load())
	}
	var snapshot string
	if e = store.db.Reader.QueryRow("SELECT request_json FROM api_history WHERE workspace_id='w'").Scan(&snapshot); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(snapshot, `"via":"workflow"`) {
		t.Fatal("lost automation provenance", snapshot)
	}
}
func TestAPINodeRequiresActualEditorBeforeNetwork(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	_, _ = actualWorkflowAPI(t, s, store)
	if _, e := store.db.Writer.Exec("DELETE FROM workspace_members WHERE workspace_id='w'"); e != nil {
		t.Fatal(e)
	}
	var sends atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sends.Add(1) }))
	defer peer.Close()
	params, _ := json.Marshal(map[string]string{"url": peer.URL})
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "api", Kind: "api_run", Params: params}}})
	got := awaitWorkflow(t, store, run.ID)
	if got.Status != RunError || sends.Load() != 0 || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "not a member") {
		t.Fatal(got, sends.Load())
	}
}
func TestAPINodeCloseCancelsBorrowedExecutorSendWithoutClosingExecutor(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	executor, _ := actualWorkflowAPI(t, s, store)
	entered := make(chan struct{})
	canceled := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done(); close(canceled) }))
	defer peer.Close()
	params, _ := json.Marshal(map[string]string{"url": peer.URL})
	startGraph(t, s, store, Graph{Nodes: []Node{{ID: "api", Kind: "api_run", Params: params}}})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("no actual API send")
	}
	s.Close()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("borrowed executor send outlived workflow close")
	}
	_, e := executor.ExecuteFor(context.Background(), "w", apiclient.Actor{UserID: "u", Agent: true}, apiclient.ExecuteRequest{Method: "GET", URL: ":invalid", BodyMode: "none"})
	if errors.Is(e, apiclient.ErrExecutorClosed) {
		t.Fatal("workflow closed borrowed API executor", e)
	}
}

func TestAPINodeStoredSecretCannotSelfConfirmNewHost(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	_, owned := actualWorkflowAPI(t, s, store)
	repo := apiclient.NewRepository(store.db)
	saved, e := repo.SaveSecureRequest(context.Background(), "w", "", apiclient.UpsertRequest{Name: "bound", Method: "GET", URL: "https://bound.fixture.invalid", BodyMode: "none", Auth: map[string]any{"type": "bearer", "token": "synthetic-fixture-secret"}}, owned)
	if e != nil {
		t.Fatal(e)
	}
	var sends atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sends.Add(1) }))
	defer peer.Close()
	params, _ := json.Marshal(map[string]any{"url": peer.URL, "auth": saved.Auth, "confirm_new_host": true})
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "api", Kind: "api_run", Params: params}}})
	got := awaitWorkflow(t, store, run.ID)
	if got.Status != RunError || sends.Load() != 0 || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "agent credentials cannot confirm") {
		t.Fatal(got, sends.Load())
	}
	if strings.Contains(strings.Join(got.Nodes[0].Logs, " "), "synthetic-fixture-secret") {
		t.Fatal("saved secret leaked to workflow logs")
	}
}
func TestAPINodePreservesActualEngineInlineTruncationFlag(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	_, _ = actualWorkflowAPI(t, s, store)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, strings.Repeat("x", 600*1024)) }))
	defer peer.Close()
	params, _ := json.Marshal(map[string]string{"url": peer.URL})
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "api", Kind: "api_run", Params: params}}})
	got := awaitWorkflow(t, store, run.ID)
	var out struct {
		Status    uint16 `json:"status"`
		Body      string `json:"body"`
		Truncated bool   `json:"truncated"`
		TooLarge  bool   `json:"too_large"`
	}
	if e := json.Unmarshal(got.Nodes[0].Output, &out); e != nil {
		t.Fatal(e)
	}
	if got.Status != RunSuccess || out.Status != 200 || !out.Truncated || out.TooLarge || len(out.Body) != 512*1024 || !strings.Contains(strings.Join(got.Nodes[0].Logs, " "), "inline size limit") {
		t.Fatal(got.Status, out.Status, len(out.Body), out.Truncated, out.TooLarge)
	}
}
func TestAPINodeCachesActualStarterBeforeDelay(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	_, _ = actualWorkflowAPI(t, s, store)
	// Source snapshots the acting user before executing nodes. A later starter
	// edit must not move the API request to a different user's cookie/history scope.
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `"actual"`) }))
	defer peer.Close()
	params, _ := json.Marshal(map[string]string{"url": peer.URL})
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "wait", Kind: "delay", Params: json.RawMessage(`{"ms":200}`)}, {ID: "api", Kind: "api_run", Params: params}}, Edges: []Edge{{ID: "a", Source: "wait", Target: "api"}}})
	end := time.Now().Add(2 * time.Second)
	for {
		v, e := store.GetRun(context.Background(), run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if len(v.Nodes) > 0 && v.Nodes[0].Status == NodeRunning {
			break
		}
		if time.Now().After(end) {
			t.Fatal(v)
		}
		time.Sleep(time.Millisecond)
	}
	if _, e := store.db.Writer.Exec("UPDATE workflow_runs SET created_by='missing-system-account' WHERE id=?", run.ID); e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, run.ID)
	if got.Status != RunSuccess {
		t.Fatal(got)
	}
}

func TestAPINodeRequiresSameOwnedEventBus(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	_, _ = actualWorkflowAPI(t, s, store)
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	options := s.o
	options.Events = bus
	other, e := NewService(options)
	if other != nil {
		other.Close()
	}
	if e == nil {
		t.Fatal("API executor with unrelated event ownership accepted")
	}
}

func TestAPINodeIdentityUsesStarterThenLatestVersionThenCreator(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	if _, e := store.db.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,created_at) VALUES('changer','changer','none','Changer','2026-01-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	wf, e := store.Create(ctx, "w", "Identity", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run, e := store.CreateRun(ctx, wf.ID, "w", json.RawMessage(`{}`), nil)
	if e != nil {
		t.Fatal(e)
	}
	if actor := s.runActor(ctx, run.ID, wf.CreatedBy); actor.ID != "u" {
		t.Fatal(actor)
	}
	text := "changed"
	wf, e = store.Publish(ctx, wf.ID, PublishPatch{Instructions: &text, Actor: ptrString("changer")})
	if e != nil {
		t.Fatal(e)
	}
	changed, e := store.CreateRun(ctx, wf.ID, "w", json.RawMessage(`{}`), nil)
	if e != nil {
		t.Fatal(e)
	}
	if actor := s.runActor(ctx, changed.ID, wf.CreatedBy); actor.ID != "changer" {
		t.Fatal(actor)
	}
	started, e := store.CreateRun(ctx, wf.ID, "w", json.RawMessage(`{}`), ptrString("u"))
	if e != nil {
		t.Fatal(e)
	}
	if actor := s.runActor(ctx, started.ID, wf.CreatedBy); actor.ID != "u" {
		t.Fatal(actor)
	}
	if _, e = store.db.Writer.Exec("UPDATE workflow_runs SET created_by='  ' WHERE id=?", started.ID); e != nil {
		t.Fatal(e)
	}
	if actor := s.runActor(ctx, started.ID, wf.CreatedBy); actor.ID != "changer" {
		t.Fatal(actor)
	}
	actor := s.runActor(ctx, "missing-run", "system-fixture")
	if actor.ID != "system-fixture" || actor.Username != "workflow" || actor.DisplayName != "Workflow" || actor.IsRoot || actor.Disabled {
		t.Fatal(actor)
	}
}
