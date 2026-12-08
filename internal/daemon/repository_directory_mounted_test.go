package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

func TestIntegratedRepositoryDirectoryMissingMount(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	for _, p := range []string{"/api/v1/git/repos/directory", "/api/v1/git/repos/resolve"} {
		status(t, call(t, f.app.handler, "GET", p, "", "", nil), 401)
		w := call(t, f.app.handler, "GET", p, "", token, nil)
		if w.Code == 404 && p == "/api/v1/git/repos/directory" {
			t.Fatal("missing directory mount", w.Body.String())
		}
	}
}
func TestIntegratedRepositoryDirectoryVisibilityQueryAndResolution(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	actor, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	other, e := workspaces.New(f.store).Create(ctx, "Beta", t.TempDir(), actor.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, r := range []struct{ id, ws, name string }{{"dir-a", ws, "Shared"}, {"dir-b", other.ID, "shared"}} {
		_, e = f.store.Writer.ExecContext(ctx, `INSERT INTO repos(id,workspace_id,name,path,remote_url,created_at) VALUES(?,?,?,?,?,'2026-01-01T00:00:00Z')`, r.id, r.ws, r.name, "/outside-workspace-private-fixture/"+r.id, "https://example.invalid/team/"+r.id+".git")
		if e != nil {
			t.Fatal(e)
		}
	}
	base := "/api/v1/git/repos/"
	w := call(t, f.app.handler, "GET", base+"directory?prefer_workspace_id="+other.ID, "", token, nil)
	status(t, w, 200)
	var v struct {
		Repos []struct {
			ID      string `json:"id"`
			Current bool   `json:"current"`
		}
		Count int `json:"workspace_count"`
	}
	if e = json.Unmarshal(w.Body.Bytes(), &v); e != nil || len(v.Repos) != 2 || v.Repos[0].ID != "dir-b" || !v.Repos[0].Current || v.Count != 2 {
		t.Fatal(w.Body.String(), e)
	}
	for _, q := range []string{"ref=dir-a", "ref=SHARED&workspace_id=" + ws, "ref=%2Foutside-workspace-private-fixture%2Fdir-a%2Fdeep", "ref=team%2Fdir-a"} {
		status(t, call(t, f.app.handler, "GET", base+"resolve?"+q, "", token, nil), 200)
	}
	status(t, call(t, f.app.handler, "GET", base+"resolve?ref=shared", "", token, nil), 409)
	status(t, call(t, f.app.handler, "GET", base+"directory?workspace_id="+ws+"&workspace_id="+ws, "", token, nil), 400)
	status(t, call(t, f.app.handler, "GET", base+"resolve?ref=a&ref=b", "", token, nil), 400)
	status(t, call(t, f.app.handler, "GET", base+"directory?Workspace_id=foreign&workspace_id[]=foreign", "", token, nil), 200)
	get := call(t, f.app.handler, "GET", base+"directory", "", token, nil)
	head := call(t, f.app.handler, "HEAD", base+"directory", "", token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != get.Header().Get("Content-Length") {
		t.Fatal(head)
	}
	status(t, call(t, f.app.handler, "BREW", base+"directory", "", "", nil), 401)
	status(t, call(t, f.app.handler, "BREW", base+"directory", "", token, nil), 405)
	u, ut := seedAccount(t, f, "dir-view", false)
	if e = workspaces.New(f.store).SetMember(ctx, ws, u.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(f.store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Git, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "GET", base+"directory", "", ut, nil)
	status(t, w, 200)
	if e = json.Unmarshal(w.Body.Bytes(), &v); e != nil || len(v.Repos) != 1 || v.Repos[0].ID != "dir-a" {
		t.Fatal(w.Body.String(), e)
	}
	status(t, call(t, f.app.handler, "GET", base+"resolve?ref=dir-b", "", ut, nil), 404)
	status(t, call(t, f.app.handler, "BREW", base+"directory", "", ut, nil), 405)
	f.app.Close()
	status(t, call(t, f.app.handler, "GET", base+"directory", "", token, nil), 503)
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
}
func TestIntegratedRepositoryDirectoryCloseJoinsOriginalIO(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	w := &assistantBlockedWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), unblock: make(chan struct{})}
	done := make(chan struct{})
	req := httptest.NewRequest("GET", "/api/v1/git/repos/directory", nil)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+token)
	body := newUsageStalledBody()
	req.Body = body
	go func() { defer close(done); f.app.handler.ServeHTTP(w, req) }()
	defer func() { w.SetWriteDeadline(time.Now()); <-done }()
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("response not writing")
	}
	closed := make(chan struct{})
	go func() { f.app.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close blocked")
	}
	select {
	case <-done:
	default:
		t.Fatal("handler outlived Close")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("original IO callback not joined")
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
}
func TestIntegratedRepositoryDirectoryMCPAndMissingGrantDenied(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	ctx := context.Background()
	actor, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := auth.New(f.store).IssueMCPToken(ctx, actor.EffectiveUser.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	_, ut := seedAccount(t, f, "directory-no-grant", false)
	for _, p := range []string{"/api/v1/git/repos/directory", "/api/v1/git/repos/resolve"} {
		status(t, call(t, f.app.handler, "GET", p, "", mcp, nil), 403)
		status(t, call(t, f.app.handler, "GET", p, "", ut, nil), 403)
	}
}

func TestIntegratedRepositoryDirectorySourceLiteralEscaping(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	w := call(t, f.app.handler, "GET", "/api/v1/git/repos/resolve?ref=%3Cmissing%3E", "", token, nil)
	status(t, w, 404)
	if !strings.Contains(w.Body.String(), "<missing>") || strings.Contains(w.Body.String(), `\u003c`) {
		t.Fatal(w.Body.String())
	}
}
