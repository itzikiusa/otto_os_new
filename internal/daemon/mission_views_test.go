package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mission"
	"otto/internal/orderedjson"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIntegratedMissionSourceAggregateSavedViews(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	base := "/api/v1/workspaces/" + ws + "/mission"
	status(t, call(t, f.app.handler, "GET", base, "", "", nil), 401)
	empty := call(t, f.app.handler, "GET", base, "", token, nil)
	status(t, empty, 200)
	if empty.Body.String() != `{"needs_you":[],"working":[],"review_ready":[],"waiting":[],"failed":[],"budget_warn":[]}` {
		t.Fatal(empty.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", base+"/views", "", token, nil), 200)
	created := call(t, f.app.handler, "POST", base+"/views", `{"name":" Waiting on me ","filter":{"bucket":"needs_you","x":1.0}}`, token, nil)
	status(t, created, 201)
	var row struct {
		ID, Name string
		Filter   map[string]any
	}
	if e := json.Unmarshal(created.Body.Bytes(), &row); e != nil {
		t.Fatal(e)
	}
	if row.Name != " Waiting on me " || row.Filter["bucket"] != "needs_you" {
		t.Fatal(row)
	}
	listed := call(t, f.app.handler, "GET", base+"/views", "", token, nil)
	status(t, listed, 200)
	var list []struct{ ID string }
	if e := json.Unmarshal(listed.Body.Bytes(), &list); e != nil || len(list) != 1 || list[0].ID != row.ID {
		t.Fatal(list, e)
	}
	status(t, call(t, f.app.handler, "DELETE", "/api/v1/mission-views/"+row.ID, "", token, nil), 204)
	status(t, call(t, f.app.handler, "DELETE", "/api/v1/mission-views/"+row.ID, "", token, nil), 404)
	listed = call(t, f.app.handler, "GET", base+"/views", "", token, nil)
	status(t, listed, 200)
	if listed.Body.String() != "[]" {
		t.Fatal(listed.Body.String())
	}
	head := call(t, f.app.handler, "HEAD", base, "", token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal(head.Header(), head.Body.String())
	}
	status(t, call(t, f.app.handler, "POST", base+"/views", `{"name":"  \t "}`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", base+"/views", `{"name":null}`, token, nil), 422)
	status(t, call(t, f.app.handler, "PUT", base+"/views", "", "", nil), 401)
	status(t, call(t, f.app.handler, "PUT", base+"/views", "", token, nil), 405)
}

func TestIntegratedMissionSavedViewsSourceWorkspaceAndUserIsolation(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	a, e := f.app.missionViews.service.CreateSaved(ctx, ws, "u1", "A", nil)
	if e != nil {
		t.Fatal(e)
	}
	_ = a
	// Source list_isolated_by_workspace preserves opaque IDs even without FKs.
	if _, e = f.app.missionViews.service.CreateSaved(ctx, "ws2", "u1", "B", nil); e != nil {
		t.Fatal(e)
	}
	list, e := f.app.missionViews.service.ListSaved(ctx, ws, "u1")
	if e != nil || len(list) != 1 || list[0].Name != "A" {
		t.Fatal(list, e)
	}
	list, e = f.app.missionViews.service.ListSaved(ctx, ws, "u2")
	if e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE saved_views SET filter_json='broken' WHERE id=?`, a.ID); e != nil {
		t.Fatal(e)
	}
	v, e := f.app.missionViews.service.GetSaved(ctx, a.ID)
	raw, _ := orderedjson.Marshal(v.Filter)
	if e != nil || string(raw) != "{}" {
		t.Fatal(string(raw), e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE saved_views SET created_at='broken' WHERE id=?`, a.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = f.app.missionViews.service.GetSaved(ctx, a.ID); e == nil {
		t.Fatal("malformed persisted timestamp accepted")
	}
	// Duplicate names are source-legal; filter missing defaults to null.
	base := "/api/v1/workspaces/" + ws + "/mission/views"
	for range 2 {
		w := call(t, f.app.handler, "POST", base, `{"name":"same"}`, token, nil)
		status(t, w, 201)
		if !strings.Contains(w.Body.String(), `"filter":null`) {
			t.Fatal(w.Body.String())
		}
	}
}

func TestIntegratedMissionSourceBucketsBoundariesAndFailures(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	actor, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	uid := actor.EffectiveUser.ID
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := f.store.Writer.ExecContext(ctx, q, args...); e != nil {
			t.Fatal(e, q)
		}
	}
	old := time.Now().UTC().Add(-301 * time.Second).Format(time.RFC3339Nano)
	for i, tc := range []struct {
		status, provider, kind string
		archived               bool
	}{{"working", "claude", "agent", false}, {"running", "codex", "agent", false}, {"idle", "claude", "agent", false}, {"idle", "shell", "agent", false}, {"exited", "claude", "agent", false}, {"reconnectable", "claude", "agent", false}, {"working", "claude", "agent", true}, {"working", "ssh", "connection", false}} {
		kind := sessionmodel.Kind(tc.kind)
		row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws, Kind: kind, Provider: tc.provider, Title: fmt.Sprintf("s%d", i), CWD: t.TempDir(), CreatedBy: uid, Meta: json.RawMessage(`{}`)})
		if e != nil {
			t.Fatal(e)
		}
		exec(`UPDATE sessions SET status=?,archived=?,last_active_at=? WHERE id=?`, tc.status, tc.archived, old, row.ID)
	}
	exec(`INSERT INTO repos(id,workspace_id,name,path,created_at)VALUES('mission-repo',?,'repo','/private',?)`, ws, old)
	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("r%02d", i)
		status := "running"
		if i == 24 {
			status = "done"
		}
		exec(`INSERT INTO pr_reviews(id,repo_id,pr_number,status,created_at,agents_json)VALUES(?,'mission-repo',?,?,?,'[]')`, id, i, status, fmt.Sprintf("2026-10-24T00:00:%02d+00:00", i))
	}
	exec(`INSERT INTO pr_review_comments(id,review_id,body,created_at)VALUES('draft','r24','draft',?)`, old)
	exec(`INSERT INTO pr_review_comments(id,review_id,body,posted,created_at)VALUES('posted','r24','posted',1,?)`, old)
	exec(`INSERT INTO workflows(id,workspace_id,name,created_by,created_at,updated_at)VALUES('mission-workflow','scratch','Build',?,?,?)`, uid, old, old)
	for i := 0; i < 23; i++ {
		exec(`INSERT INTO workflow_runs(id,workflow_id,workspace_id,status,started_at)VALUES(?,'mission-workflow',?,'error',?)`, fmt.Sprintf("wf%02d", i), ws, fmt.Sprintf("2026-10-24T00:01:%02d+00:00", i))
	}
	for i := 0; i < 23; i++ {
		exec(`INSERT INTO swarm_runs(id,swarm_id,workspace_id,agent_id,status,error,cost_usd,enqueued_at,started_at)VALUES(?,'swarm',?,'agent','error',?,1.0,?,'invalid')`, fmt.Sprintf("sw%02d", i), ws, strings.Repeat("a", 79)+"猫", fmt.Sprintf("2026-10-24T00:02:%02d+00:00", i))
	}
	w := call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws+"/mission", "", token, nil)
	status(t, w, 200)
	var view mission.View
	if e = json.Unmarshal(w.Body.Bytes(), &view); e != nil {
		t.Fatal(e)
	}
	if len(view.Working) != 2 || len(view.Waiting) != 2 || len(view.NeedsYou) != 1 || view.NeedsYou[0].Title != "s2" {
		t.Fatal(view)
	}
	if len(view.ReviewReady) != 20 || view.ReviewReady[0].ID != "r24" || view.ReviewReady[0].Title != "PR #24 — 1 draft comment" || view.ReviewReady[0].Repo == nil || *view.ReviewReady[0].Repo != "repo" {
		t.Fatal(view.ReviewReady)
	}
	if len(view.Failed) != 40 || view.Failed[0].ID != "wf22" || view.Failed[19].ID != "wf03" || view.Failed[20].ID != "sw22" || view.Failed[39].ID != "sw03" || view.Failed[0].Title != "Build run failed" || view.Failed[20].Title != "Swarm run failed: "+strings.Repeat("a", 79) || view.Failed[20].CostUSD == nil || *view.Failed[20].CostUSD != 1 {
		t.Fatal(view.Failed)
	}
	if !strings.Contains(w.Body.String(), `"cost_usd":1.0`) {
		t.Fatal(w.Body.String())
	}
	// Existing cached view remains until source3s expiry; another owned App has no
	// shared global cache and cannot observe data belonging to this fixture.
	exec(`UPDATE sessions SET status='exited'`)
	again := call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws+"/mission", "", token, nil)
	status(t, again, 200)
	if again.Body.String() != w.Body.String() {
		t.Fatal("source cache not reused")
	}
	f2, token2, ws2 := workbenchActualFixture(t)
	other := call(t, f2.app.handler, "GET", "/api/v1/workspaces/"+ws2+"/mission", "", token2, nil)
	status(t, other, 200)
	if strings.Contains(other.Body.String(), "s2") {
		t.Fatal("cross-store cache leaked")
	}
	// Broken independent review/swarm tables are best-effort sources, not an
	// aggregate failure, and do not remove already readable session sources.
	exec(`DROP TABLE pr_review_comments`)
	exec(`DROP TABLE pr_reviews`)
	exec(`DROP TABLE swarm_runs`)
	fresh, e := mission.New(f.store, f.app.sessions, f.app.usage.budgets)
	if e != nil {
		t.Fatal(e)
	}
	v, e := fresh.View(ctx, ws)
	if e != nil || len(v.ReviewReady) != 0 || len(v.Failed) != 20 {
		t.Fatal(v, e)
	}
}

func TestIntegratedMissionSourceAuthorityAndExtractorOrder(t *testing.T) {
	t.Parallel()
	f, rootToken, ws := workbenchActualFixture(t)
	ctx := context.Background()
	base := "/api/v1/workspaces/" + ws + "/mission"
	user, token := seedAccount(t, f, "mission-viewer", false)
	if _, e := f.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,'viewer')`, ws, user.ID); e != nil {
		t.Fatal(e)
	}
	grants := f.app.grants
	if e := grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		method, suffix, body string
		want                 int
	}{{"GET", "", "", 200}, {"GET", "/views", "", 200}, {"HEAD", "", "", 403}, {"POST", "/views", `{"name":null}`, 403}, {"POST", "/views", `{"name":"valid"}`, 403}} {
		w := call(t, f.app.handler, tc.method, base+tc.suffix, tc.body, token, nil)
		status(t, w, tc.want)
		if tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal("HEAD problem body")
		}
	}
	if e := grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "HEAD", base, "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", base+"/views", `{"name":null}`, token, nil), 422)
	status(t, call(t, f.app.handler, "POST", base+"/views", `{"name":"valid"}`, token, nil), 403)
	// Deletion requires ownership and Viewer (creation requires Editor).
	own, e := f.app.missionViews.service.CreateSaved(ctx, ws, user.ID, "owned", nil)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/mission-views/" + own.ID
	other, otherToken := seedAccount(t, f, "mission-other", false)
	if e = grants.SetGrants(ctx, other.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "DELETE", path, "", otherToken, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "not your saved view") {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "DELETE", path, "", token, nil), 204)
	own, e = f.app.missionViews.service.CreateSaved(ctx, ws, user.ID, "root-delete", nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "DELETE", "/api/v1/mission-views/"+own.ID, "", rootToken, nil), 204)
	// Source only interprets opaque filter in client; scalars, arrays, null and
	// arbitrary valid filter fields must survive, while duplicate struct fields
	// and invalid JSON keep the shared Axum/Serde classifications.
	if _, e = f.store.Writer.Exec(`UPDATE workspace_members SET role='editor' WHERE workspace_id=? AND user_id=?`, ws, user.ID); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		body string
		want int
	}{{`{"name":"n","filter":null}`, 201}, {`["sequence"]`, 201}, {`["sequence",{"bucket":"failed"}]`, 201}, {`{"name":"n","filter":false}`, 201}, {`{"name":"n","filter":[1,2.0]}`, 201}, {`{"name":"n","filter":{"a":1,"a":2}}`, 201}, {`{"name":"n","filter":null,"filter":null}`, 422}, {`{"name":"n","if_version":true,"filter":{"sort":true}}`, 201}, {`{"name":"n","name":"again"}`, 422}, {`{"filter":{}}`, 422}, {`[]`, 422}, {`null`, 422}, {`{"name":"n"} trailing`, 400}, {`{"name":"n","filter":1e400}`, 400}} {
		status(t, call(t, f.app.handler, "POST", base+"/views", tc.body, token, nil), tc.want)
	}
	scratch := "/api/v1/workspaces/scratch/mission"
	status(t, call(t, f.app.handler, "GET", scratch, "", "", nil), 401)
	w = call(t, f.app.handler, "GET", scratch, "", rootToken, nil)
	status(t, w, 404)
	if w.Body.Len() != 0 {
		t.Fatal("scratch refusal not empty")
	}
	// Feature matrix is Agents, not MissionControl.
	if e = grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.MissionControl, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", base, "", token, nil), 403)
}

type missionBlockedBody struct {
	entered, closed chan struct{}
	once            sync.Once
	closeOnce       sync.Once
}

func (b *missionBlockedBody) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.EOF
}
func (b *missionBlockedBody) Close() error {
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}
func TestIntegratedMissionCloseJoinsAcceptedOriginalBodyThroughSharedIngress(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	body := &missionBlockedBody{entered: make(chan struct{}), closed: make(chan struct{})}
	request := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/mission/views", body)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Host = "localhost"
	request.RemoteAddr = "127.0.0.1:32123"
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(httptest.NewRecorder(), request) }()
	select {
	case <-body.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("body never admitted")
	}
	closed := make(chan struct{})
	go func() { f.app.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not join accepted IO")
	}
	select {
	case <-done:
	default:
		t.Fatal("accepted handler remains alive")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("original body remains open")
	}
	f.app.Close()
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws+"/mission", "", token, nil), 503)
}

// Source otto-state/saved_views.rs::create_list_delete, retaining each assertion.
func TestSourceSavedViewsCreateListDelete(t *testing.T) {
	t.Parallel()
	f, _, _ := workbenchActualFixture(t)
	repo := f.app.missionViews.service
	ctx := context.Background()
	filter, e := orderedjson.Decode([]byte(`{"bucket":"needs_you"}`))
	if e != nil {
		t.Fatal(e)
	}
	v, e := repo.CreateSaved(ctx, "ws1", "u1", "Waiting on me", filter)
	if e != nil {
		t.Fatal(e)
	}
	if v.Name != "Waiting on me" {
		t.Fatal(v.Name)
	}
	raw, _ := orderedjson.Marshal(v.Filter)
	if string(raw) != `{"bucket":"needs_you"}` {
		t.Fatal(string(raw))
	}
	list, e := repo.ListSaved(ctx, "ws1", "u1")
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 {
		t.Fatal(len(list))
	}
	if list[0].ID != v.ID {
		t.Fatal(list[0].ID, v.ID)
	}
	if e = repo.DeleteSaved(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	list, e = repo.ListSaved(ctx, "ws1", "u1")
	if e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	e = repo.DeleteSaved(ctx, v.ID)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.NotFound {
		t.Fatal(e)
	}
}

// Source otto-state/saved_views.rs::list_isolated_by_workspace.
func TestSourceSavedViewsListIsolatedByWorkspace(t *testing.T) {
	t.Parallel()
	f, _, _ := workbenchActualFixture(t)
	repo := f.app.missionViews.service
	ctx := context.Background()
	if _, e := repo.CreateSaved(ctx, "ws1", "u1", "A", orderedjson.New()); e != nil {
		t.Fatal(e)
	}
	if _, e := repo.CreateSaved(ctx, "ws2", "u1", "B", orderedjson.New()); e != nil {
		t.Fatal(e)
	}
	list, e := repo.ListSaved(ctx, "ws1", "u1")
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 {
		t.Fatal(len(list))
	}
	if list[0].Name != "A" {
		t.Fatal(list[0].Name)
	}
}
