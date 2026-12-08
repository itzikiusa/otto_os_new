package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/memory"
	"otto/internal/workspaces"
	"testing"
	"time"
)

func TestIntegratedWorkspaceSearchMissingMount(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	p := "/api/v1/workspaces/" + ws + "/search?q=needle"
	status(t, call(t, f.app.handler, "GET", p, "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", p, "", token, nil), 200)
}
func TestIntegratedWorkspaceSearchSourceFeatureAndMemoryVisibility(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	u, ut := seedAccount(t, f, "search-reader", false)
	other, _ := seedAccount(t, f, "search-other", false)
	if e := workspaces.New(f.store).SetMember(ctx, ws, u.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	_, e := f.store.Writer.ExecContext(ctx, `INSERT INTO workflows(id,workspace_id,name,created_by,created_at,updated_at) VALUES('sensitive-workflow',?,'Sensitive workflow',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, ws, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	ids := []string{}
	for _, v := range []struct{ title, vis, creator string }{{"Sensitive shared", "shared", other.ID}, {"Sensitive private", "private", other.ID}, {"Sensitive owned", "private", u.ID}} {
		n := memory.DefaultNewMemory()
		n.Scope = memory.Workspace
		n.Kind = "note"
		n.Title = v.title
		n.Body = v.title
		n.SourceKind = "manual"
		n.Visibility = v.vis
		rows, e := f.app.memory.service.Save(ctx, ws, v.creator, []memory.NewMemory{n})
		if e != nil || len(rows) != 1 {
			t.Fatal(rows, e)
		}
		ids = append(ids, rows[0].ID)
	}
	read := func(tok string) map[string]bool {
		t.Helper()
		w := call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws+"/search?q=Sensitive", "", tok, nil)
		status(t, w, 200)
		var rows []struct {
			ID string `json:"id"`
		}
		if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil {
			t.Fatal(e)
		}
		m := map[string]bool{}
		for _, r := range rows {
			m[r.ID] = true
		}
		return m
	}
	grant := func(gs []access.Grant) {
		t.Helper()
		if e := f.app.grants.SetGrants(ctx, u.ID, gs); e != nil {
			t.Fatal(e)
		}
	}
	grant([]access.Grant{{Feature: access.Agents, Capability: access.View}})
	got := read(ut)
	if len(got) != 0 {
		t.Fatal("Agents grant leaked denied modules", got)
	}
	grant([]access.Grant{{Feature: access.Agents, Capability: access.View}, {Feature: access.Workflows, Capability: access.View}, {Feature: access.Product, Capability: access.View}})
	got = read(ut)
	if !got["sensitive-workflow"] || !got[ids[0]] || got[ids[1]] || !got[ids[2]] {
		t.Fatal(got, ids)
	}
	if !read(token)[ids[1]] {
		t.Fatal("root private memory bypass lost")
	}
	var count int
	if e = f.store.Reader.QueryRowContext(ctx, `SELECT SUM(access_count) FROM memories WHERE workspace_id=?`, ws).Scan(&count); e != nil || count != 0 {
		t.Fatal("aggregate search changed memory access counters", count, e)
	}
	p := "/api/v1/workspaces/" + ws + "/search"
	status(t, call(t, f.app.handler, "GET", p+"?q=a&q=b", "", ut, nil), 400)
	w := call(t, f.app.handler, "GET", p+"?Q=Sensitive&q[]=Sensitive", "", ut, nil)
	status(t, w, 200)
	if w.Body.String() != "[]" {
		t.Fatal(w.Body.String())
	}
	head := call(t, f.app.handler, "HEAD", p+"?q=Sensitive", "", ut, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 {
		t.Fatal("HEAD body")
	}
	status(t, call(t, f.app.handler, "BREW", p, "", "", nil), 401)
	status(t, call(t, f.app.handler, "BREW", p, "", ut, nil), 405)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/scratch/search?q=Sensitive", "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/scratch/search?q=Sensitive", "", token, nil), 404)
	mcp, e := auth.New(f.store).IssueMCPToken(ctx, u.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", p, "", mcp, nil), 403)
}
func TestIntegratedWorkspaceSearchCloseJoinsAcceptedResponse(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	w := &assistantBlockedWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), unblock: make(chan struct{})}
	done := make(chan struct{})
	req := httptest.NewRequest("GET", "/api/v1/workspaces/"+ws+"/search", nil)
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
		t.Fatal("not writing")
	}
	closed := make(chan struct{})
	go func() { f.app.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("close blocked")
	}
	select {
	case <-done:
	default:
		t.Fatal("handler outlived Close")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("original body callback not joined")
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", req.URL.String(), "", token, nil), 503)
}
func TestIntegratedWorkspaceSearchAllMetadataSourcesRankCapsAndVault(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	actor, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	by := actor.EffectiveUser.ID
	statements := []string{
		`INSERT INTO product_stories(id,workspace_id,source_kind,account_id,source_key,title,url,created_by,created_at,updated_at) VALUES('search-story','other-provenance','jira','none','KEY','Needle story','',?2,?3,?3)`,
		`INSERT INTO workflows(id,workspace_id,name,description,created_by,created_at,updated_at) VALUES('search-workflow',?1,'Needle workflow','',?2,?3,?3)`,
		`INSERT INTO api_requests(id,workspace_id,name,method,url,created_at,updated_at) VALUES('search-api',?1,'Needle API','GET','https://example.invalid',?3,?3)`,
		`INSERT INTO swarms(id,workspace_id,name,created_by,created_at,updated_at) VALUES('search-swarm',?1,'Swarm',?2,?3,?3)`,
		`INSERT INTO swarm_projects(id,swarm_id,workspace_id,name,created_by,created_at,updated_at) VALUES('search-project','search-swarm',?1,'Needle project',?2,?3,?3)`,
		`INSERT INTO swarm_tasks(id,project_id,swarm_id,workspace_id,title,created_by,created_at,updated_at) VALUES('search-task','search-project','search-swarm',?1,'Needle task',?2,?3,?3)`,
		`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('search-repo',?1,'Needle repo','/private/otto-metadata-fixture',?3)`,
		`INSERT INTO broker_clusters(id,workspace_id,name,bootstrap_servers,created_by,created_at) VALUES('search-broker',NULL,'Needle broker','never-contact.invalid',?2,?3)`,
		`INSERT INTO canvas_scenes(id,workspace_id,title,doc_json,section,created_by,created_at,updated_at) VALUES('search-canvas',?1,'Needle canvas','{}','',?2,?3,?3)`,
	}
	for _, q := range statements {
		if _, e = f.store.Writer.ExecContext(ctx, q, ws, by, "2026-01-01T00:00:00Z"); e != nil {
			t.Fatal(q, e)
		}
	}
	root := t.TempDir()
	v, e := f.app.vault.engine.Register(ctx, ws, "Search", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.app.vault.engine.WriteNote(ctx, ws, v.ID, "needle.md", "# Needle note\nOwned private fixture.", nil); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 6; i++ {
		if _, e = f.store.Writer.ExecContext(ctx, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES(?,?,?,?,?)`, fmt.Sprintf("cap-%d", i), ws, fmt.Sprintf("Needle repo %d", i), fmt.Sprintf("/private/otto-search-cap-%d", i), "2026-01-01T00:00:00Z"); e != nil {
			t.Fatal(e)
		}
	}
	w := call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws+"/search?q=Needle", "", token, nil)
	status(t, w, 200)
	var rows []struct {
		Kind    string   `json:"kind"`
		ID      string   `json:"id"`
		Actions []string `json:"actions"`
	}
	if e = json.Unmarshal(w.Body.Bytes(), &rows); e != nil {
		t.Fatal(e)
	}
	kinds := map[string]int{}
	for _, r := range rows {
		kinds[r.Kind]++
		if r.Kind == "canvas" && (len(r.Actions) != 1 || r.Actions[0] != "Open in Canvas") {
			t.Fatal(r)
		}
	}
	for _, kind := range []string{"story", "workflow", "api_request", "swarm_project", "swarm_task", "repo", "broker_cluster", "canvas", "vault_note"} {
		if kinds[kind] == 0 {
			t.Fatal("source missing", kind, w.Body.String())
		}
	}
	if kinds["repo"] != 5 {
		t.Fatal("per-source cap lost", kinds)
	}
	if len(rows) < 2 || rows[len(rows)-1].Kind != "vault_note" {
		t.Fatal("empty recency Vault tie ordering changed", rows)
	}
}

func TestIntegratedWorkspaceSearchSourcePathExtractionOrder(t *testing.T) {
	t.Parallel()
	f, token, _ := workbenchActualFixture(t)
	p := "/api/v1/workspaces/%FF/search?q=a&q=b"
	status(t, call(t, f.app.handler, "GET", p, "", "", nil), 401)
	w := call(t, f.app.handler, "GET", p, "", token, nil)
	status(t, w, 400)
	if w.Body.String() != "Invalid URL: Invalid UTF-8 in `id`" {
		t.Fatal(w.Body.String())
	}
}
