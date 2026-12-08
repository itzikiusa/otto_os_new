package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/projectsrepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/swarmrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

// No direct composeProjects call: only actual application dispatch can satisfy
// the first admission predicate and the canonical-row/session assertions.
func TestApplicationProjectsMountedActualAuthorityAndCanonicalRows(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/private-projects/projects", "", "", nil), 401)
	if !f.app.sessions.DependenciesMatch(f.store, f.app.eventBus) {
		t.Fatal("application Manager has foreign state/event authority")
	}
	owner, token := seedAccount(t, f, "actual-project-owner", true)
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces", `{"name":"actual private projects","root_path":"`+filepath.ToSlash(t.TempDir())+`"}`, token, nil)
	status(t, w, 200)
	ws := jsonBody(t, w)["id"].(string)
	ctx := context.Background()
	old, e := swarmrepo.New(f.store).CreateProject(ctx, swarmrepo.NewProject{SwarmID: "actual-team", WorkspaceID: ws, Name: "original Swarm project", OrderIdx: 7, CreatedBy: owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/projects/" + old.ID
	w = call(t, f.app.handler, "PUT", path, `{"name":"shared source row","context_version":1}`, token, nil)
	status(t, w, 200)
	existing, e := swarmrepo.New(f.store).GetProject(ctx, old.ID)
	if e != nil || existing.SwarmID != "actual-team" || existing.OrderIdx != 7 || existing.Name != "shared source row" {
		t.Fatal(existing, e)
	}
	w = call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/projects", `{"name":"standalone actual project","repo_path":"/outside/workspace/source-reference"}`, token, nil)
	status(t, w, 200)
	var p projectsrepo.Project
	if e = json.Unmarshal(w.Body.Bytes(), &p); e != nil {
		t.Fatal(e)
	}
	if p.SwarmID != nil || p.RepoPath == nil || *p.RepoPath != "/outside/workspace/source-reference" {
		t.Fatal(p)
	}
	saved, e := projectsrepo.New(f.store).Get(ctx, p.ID)
	if e != nil || saved.Name != p.Name {
		t.Fatal(saved, e)
	}
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws, Kind: sessionmodel.Agent, Provider: "private-not-launched", Title: "actual SQL membership", CWD: t.TempDir(), CreatedBy: owner.ID, Meta: json.RawMessage(`{"project_id":"` + p.ID + `"}`)})
	if e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "GET", "/api/v1/projects/"+p.ID+"/sessions", "", token, nil)
	status(t, w, 200)
	var members []sessionmodel.Session
	if e = json.Unmarshal(w.Body.Bytes(), &members); e != nil || len(members) != 1 || members[0].ID != row.ID {
		t.Fatal(w.Body.String(), e)
	}
	reader, readToken := seedAccount(t, f, "actual-project-viewer", false)
	if e = workspaces.New(f.store).SetMember(ctx, ws, reader.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(f.store).SetGrants(ctx, reader.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", path, "", readToken, nil), 200)
	w = call(t, f.app.handler, "HEAD", path, "", readToken, nil)
	status(t, w, 403)
	if w.Body.Len() != 0 {
		t.Fatal("mounted HEAD error leaked body", w.Body.String())
	}
	status(t, call(t, f.app.handler, "DELETE", path, "", token, nil), 405)
	f.app.Close()
	late := &automationUntouchedBody{}
	w = call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/projects", `{`, token, func(q *http.Request) { q.Body = late })
	status(t, w, 503)
	if late.reads != 0 || late.closes != 0 {
		t.Fatal("closed app Projects touched body")
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("app closed borrowed Store", e)
	}
}

func TestApplicationProjectsCloseJoinsAcceptedOriginalBody(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "actual-project-close-owner", true)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/private-projects/projects", "", "", nil), 401)
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces", `{"name":"private close","root_path":"`+filepath.ToSlash(t.TempDir())+`"}`, token, nil)
	status(t, w, 200)
	ws := jsonBody(t, w)["id"].(string)
	body := &automationBlockedBody{entered: make(chan struct{}), closed: make(chan struct{}), release: make(chan struct{}), readDone: make(chan struct{})}
	released := false
	defer func() {
		if !released {
			close(body.release)
		}
	}()
	request := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/projects", body)
	request.Host = "localhost"
	request.RemoteAddr = "127.0.0.1:32123"
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(httptest.NewRecorder(), request) }()
	select {
	case <-body.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("mounted JSON extractor never read original body")
	}
	// Observe actual borrowed-owner teardown; it must remain behind the
	// admitted Projects callback, not merely behind application.Close return.
	managerStopped, busStopped := make(chan struct{}), make(chan struct{})
	stopManager, stopBus := f.app.stopSessions, f.app.closeEvents
	f.app.stopSessions = func() {
		close(managerStopped)
		if stopManager != nil {
			stopManager()
		}
	}
	f.app.closeEvents = func() {
		close(busStopped)
		if stopBus != nil {
			stopBus()
		}
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-body.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("application shutdown did not close admitted original body")
	}
	select {
	case <-closed:
		t.Fatal("app Close escaped original Body.Close callback")
	default:
	}
	select {
	case <-managerStopped:
		t.Fatal("borrowed Manager stopped before Projects callback joined")
	default:
	}
	select {
	case <-busStopped:
		t.Fatal("borrowed Bus owner stopped before Projects callback joined")
	default:
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed Store closed before callback join", e)
	}
	close(body.release)
	released = true
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("app Close did not join after callback released")
	}
	select {
	case <-handled:
	default:
		t.Fatal("handler escaped application Close")
	}
}
