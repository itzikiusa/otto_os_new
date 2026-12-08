//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/apiclient"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workflows"
	"otto/internal/workspaces"
)

func mountedAPIClientWorkflowFixture(t *testing.T) (*bootFixture, identity.User, string, workspaces.Workspace) {
	t.Helper()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	owner, token := seedAccount(t, f, "shared-api-workflow-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Shared API workflow", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); e != nil {
		t.Fatal(e)
	}
	// A real registered private path short-circuits source Git preflight. Nothing
	// shells out, initializes a checkout, reads a user repository or reaches Git.
	if _, e = gitservice.NewStore(f.store).CreateRepo(context.Background(), gitservice.NewRepo{WorkspaceID: ws.ID, Name: "private registered API", Path: ws.RootPath}); e != nil {
		t.Fatal(e)
	}
	if f.app.apiClient == nil || f.app.apiClient.executor == nil || f.app.workflows == nil {
		t.Fatal("application did not compose actual API/workflow owners")
	}
	if f.app.apiClient.executor.EventBus() != f.app.eventBus {
		t.Fatal("API executor borrowed a different event bus")
	}
	return f, owner, token, ws
}
func mountedAPIClientStartRun(t *testing.T, f *bootFixture, token string, ws workspaces.Workspace, target string) workflows.WorkflowRun {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"name": "Private api_run", "graph": map[string]any{"nodes": []any{map[string]any{"id": "start", "kind": "manual_trigger"}, map[string]any{"id": "api", "kind": "api_run", "params": map[string]any{"url": target}}}, "edges": []any{map[string]any{"id": "edge", "source": "start", "target": "api"}}}})
	wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/workflows", string(body), token, nil))
	input, _ := json.Marshal(map[string]any{"input": map[string]string{"working_directory": ws.RootPath}})
	return mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+wf.ID+"/run", string(input), token, nil))
}

// HTTP establishes a real cookie in the owner/workspace scope; api_run must use
// that same jar, not a second HTTP engine with coincidentally shared SQL rows.
func TestIntegratedAPIClientWorkflowBorrowsActualCookieHistoryAndExecutor(t *testing.T) {
	f, owner, token, ws := mountedAPIClientWorkflowFixture(t)
	var cookieSeen atomic.Bool
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			http.SetCookie(w, &http.Cookie{Name: "owned-session", Value: "private-fixture", Path: "/"})
		} else {
			cookie, e := r.Cookie("owned-session")
			if e != nil || cookie.Value != "private-fixture" {
				t.Error("workflow did not borrow HTTP executor cookie scope")
			} else {
				cookieSeen.Store(true)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`)
	}))
	defer peer.Close()
	body, _ := json.Marshal(map[string]any{"method": "GET", "url": peer.URL + "/login"})
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/api-client/execute", string(body), token, nil), 200)
	run := mountedAPIClientStartRun(t, f, token, ws, peer.URL+"/workflow")
	mountedWorkflowWait(t, f, run.ID, func(r workflows.WorkflowRun) bool { return r.Status == workflows.RunSuccess })
	if !cookieSeen.Load() {
		t.Fatal("api_run never used established HTTP cookie")
	}
	rows, e := apiclient.NewRepository(f.store).ListHistory(context.Background(), ws.ID, apiclient.HistoryQuery{Limit: 20})
	if e != nil || len(rows) != 2 {
		t.Fatal("HTTP/workflow history differs", len(rows), e)
	}
	foundHuman, foundWorkflow := false, false
	for _, row := range rows {
		request, ok := row.Request.(map[string]any)
		if !ok {
			t.Fatal("history request is not source JSON object")
		}
		source, ok := request["source"].(map[string]any)
		if !ok {
			t.Fatal("history attribution missing")
		}
		switch source["kind"] {
		case "human":
			foundHuman = true
		case "agent":
			if source["via"] == "workflow" {
				foundWorkflow = true
			}
		}
	}
	if !foundHuman || !foundWorkflow {
		t.Fatal("mounted shared history lost source attribution", foundHuman, foundWorkflow)
	}
	// A workflow service borrows the executor. Retiring that borrower must not
	// close the API owner or its cookie jar; the HTTP surface remains operational.
	f.app.workflows.service.Close()
	body, _ = json.Marshal(map[string]any{"method": "GET", "url": peer.URL + "/after-workflow-close"})
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/api-client/execute", string(body), token, nil), 200)
	if _, e = f.app.apiClient.executor.Execute(context.Background(), ws.ID, owner.ID, apiclient.ExecuteRequest{Method: "GET", URL: peer.URL + "/direct-borrowed-owner"}); e != nil {
		t.Fatal("workflow closed borrowed executor", e)
	}
}

func TestIntegratedAPIClientShutdownJoinsOriginalBodyBeforeBorrowedOwners(t *testing.T) {
	f, owner, token, ws := mountedAPIClientWorkflowFixture(t)
	probe := f.app.eventBus.Subscribe()
	defer probe.Close()
	deadline := new(atomic.Bool)
	body := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: deadline}
	defer body.notificationHostBody.Close()
	defer func() {
		select {
		case <-body.mayReturn:
		default:
			close(body.mayReturn)
		}
	}()
	request := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws.ID+"/api-client/collections", body)
	request.Host = "localhost"
	request.RemoteAddr = "127.0.0.1:32123"
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	writer := &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: deadline, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(writer, request) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("mounted API body extractor not entered")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-body.started:
	case <-time.After(3 * time.Second):
		t.Fatal("application did not interrupt original API body")
	}
	if body.beforeDeadline.Load() {
		t.Fatal("original transport body closed before read deadline")
	}
	select {
	case <-closed:
		t.Fatal("application closed before body callback joined")
	case <-time.After(30 * time.Millisecond):
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed Store closed before admitted callback", e)
	}
	if _, e := f.app.eventBus.Publish(events.NotificationsChanged{UserID: owner.ID}); e != nil {
		t.Fatal("bus closed before admitted API callback", e)
	}
	receiveCtx, receiveCancel := context.WithTimeout(context.Background(), time.Second)
	defer receiveCancel()
	for {
		event, e := probe.Recv(receiveCtx)
		if e != nil {
			t.Fatal("owned bus probe could not receive before callback join", e)
		}
		if changed, ok := event.(events.NotificationsChanged); ok && changed.UserID == owner.ID {
			break
		}
	}

	close(body.mayReturn)
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("application did not finish after callback joined")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("mounted handler not joined")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("application closed borrowed Store", e)
	}
	if _, e := f.app.eventBus.Publish(events.NotificationsChanged{UserID: "private-after-close"}); !errors.Is(e, events.ErrClosed) {
		t.Fatal("joined application did not close actual event bus", e)
	}

	if _, e := f.app.apiClient.executor.Execute(context.Background(), ws.ID, owner.ID, apiclient.ExecuteRequest{Method: "GET", URL: "http://127.0.0.1:1/never-called"}); !errors.Is(e, apiclient.ErrExecutorClosed) {
		t.Fatal("application left owned executor admitted", e)
	}
}

func TestIntegratedAPIClientShutdownCancelsAndJoinsBorrowedWorkflowSend(t *testing.T) {
	f, owner, token, ws := mountedAPIClientWorkflowFixture(t)
	entered, peerDone := make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"unfinished":`)
		w.(http.Flusher).Flush()
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
		close(peerDone)
	}))
	defer peer.Close()
	// Release only on test exit, before peer.Close, so a failing shutdown
	// assertion cannot deadlock fixture cleanup. Normal assertions still demand
	// actual request cancellation before this channel is ever closed.
	defer close(release)
	mountedAPIClientStartRun(t, f, token, ws, peer.URL)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("mounted workflow never reached actual API executor")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("app shutdown did not cancel/join workflow send")
	}
	select {
	case <-peerDone:
	case <-time.After(time.Second):
		t.Fatal("private upstream body remained active after app shutdown")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
	if _, e := f.app.apiClient.executor.Execute(context.Background(), ws.ID, owner.ID, apiclient.ExecuteRequest{Method: "GET", URL: peer.URL}); !errors.Is(e, apiclient.ErrExecutorClosed) {
		t.Fatal(e)
	}
	rows, e := apiclient.NewRepository(f.store).ListHistory(context.Background(), ws.ID, apiclient.HistoryQuery{Limit: 20})
	if e != nil || len(rows) != 1 {
		t.Fatal("canceled send did not finish history before state retirement", len(rows), e)
	}
	raw, _ := json.Marshal(rows[0].Response)
	if !strings.Contains(string(raw), "error") {
		t.Fatal("canceled live send recorded success", string(raw))
	}
}
