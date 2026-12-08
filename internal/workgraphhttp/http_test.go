package workgraphhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workgraph"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

type fixtureData struct {
	store                                *state.Store
	svc                                  *workgraph.Service
	tokens                               *auth.Repo
	handler                              http.Handler
	ws, other                            string
	root, user, viewer, outsider, denied identity.User
	bearers                              map[string]string
	sub                                  *events.Subscription
}

func fixture(t *testing.T) *fixtureData {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "http.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixtureData{store: s, tokens: auth.New(s), bearers: map[string]string{}}
	for _, x := range []struct {
		name   string
		target *identity.User
		root   bool
	}{{"root", &f.root, true}, {"user", &f.user, false}, {"viewer", &f.viewer, false}, {"outsider", &f.outsider, false}, {"denied", &f.denied, false}} {
		*x.target, e = identity.New(s).Create(ctx, x.name, "private fixture", x.name, x.root)
		if e != nil {
			t.Fatal(e)
		}
		raw, _, e := f.tokens.IssueAPIToken(ctx, x.target.ID, nil)
		if e != nil {
			t.Fatal(e)
		}
		f.bearers[x.name] = raw
	}
	ws, e := workspaces.New(s).Create(ctx, "W", t.TempDir(), f.user.ID)
	if e != nil {
		t.Fatal(e)
	}
	other, e := workspaces.New(s).Create(ctx, "Other", t.TempDir(), f.root.ID)
	if e != nil {
		t.Fatal(e)
	}
	f.ws, f.other = ws.ID, other.ID
	for _, u := range []identity.User{f.user, f.outsider} {
		if e = access.NewGrantsRepo(s).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.MissionControl, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	if e = access.NewGrantsRepo(s).SetGrants(ctx, f.viewer.ID, []access.Grant{{Feature: access.MissionControl, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(s).SetGrants(ctx, f.denied.ID, []access.Grant{{Feature: access.MissionControl, Capability: access.None}}); e != nil {
		t.Fatal(e)
	}
	for _, x := range []struct {
		user identity.User
		role workspaces.Role
	}{{f.viewer, workspaces.Viewer}, {f.denied, workspaces.Editor}} {
		if e = workspaces.New(s).SetMember(ctx, f.ws, x.user.ID, x.role); e != nil {
			t.Fatal(e)
		}
	}
	bus, _ := events.NewBus(64)
	t.Cleanup(bus.Close)
	f.sub = bus.Subscribe()
	t.Cleanup(f.sub.Close)
	f.svc = workgraph.New(workgraph.NewRepo(s), bus)
	f.handler, e = New(Options{Service: f.svc, Resolve: func(r *http.Request) (auth.Context, error) {
		raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		return f.tokens.Authenticate(r.Context(), raw)
	}, Policy: NewPolicy(s, func(r *http.Request, a auth.Context, _ string) error {
		if r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" {
			return nil
		}
		id := a.ManagedSessionID
		if id == nil {
			id = a.MCPSessionID
		}
		if id == nil {
			return nil
		}
		row, e := sessionsrepo.New(s).Get(r.Context(), *id)
		if e != nil {
			return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(row.Meta, &obj) != nil {
			return core.Error{Kind: core.Forbidden}
		}
		var readonly bool
		_ = json.Unmarshal(obj["read_only"], &readonly)
		if readonly {
			return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
		}
		return nil
	})})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *fixtureData) call(t *testing.T, method, tail, body, who string) *httptest.ResponseRecorder {
	t.Helper()
	path := "/api/v1/workspaces/" + f.ws + "/workgraph" + tail
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if raw := f.bearers[who]; raw != "" {
		r.Header.Set("Authorization", "Bearer "+raw)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}
func (f *fixtureData) item(t *testing.T, kind workgraph.WorkKind, source, title, workspace string) workgraph.WorkItem {
	t.Helper()
	v, e := f.svc.Record(context.Background(), workgraph.WorkItemUpsert{WorkspaceID: workspace, Kind: kind, SourceID: source, Title: title, Status: workgraph.StatusRunning, OwnerKind: workgraph.ActorUser, RiskLevel: workgraph.RiskMedium})
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func expect(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status%d want%d %s", w.Code, status, w.Body.String())
	}
}
func TestRealSourceReadPatchEdgesApprovalsAndEvents(t *testing.T) {
	f := fixture(t)
	one := f.item(t, workgraph.KindReview, "one", "50% one", f.ws)
	two := f.item(t, workgraph.KindPR, "two", "two", f.ws)
	foreign := f.item(t, workgraph.KindReview, "foreign", "foreign", f.other)
	expect(t, f.call(t, "GET", "/summary", "", "user"), 200)
	w := f.call(t, "GET", "/items?kind=unknown&status=unknown&risk=unknown&q=50%25", "", "viewer")
	expect(t, w, 200)
	var items []workgraph.WorkItem
	if json.Unmarshal(w.Body.Bytes(), &items) != nil || len(items) != 1 || items[0].ID != one.ID {
		t.Fatal(w.Body.String())
	}
	w = f.call(t, "GET", "/items/"+one.ID, "", "user")
	expect(t, w, 200)
	var detail map[string]any
	if json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail["id"] != one.ID || detail["item"] != nil || detail["pending_approvals"] != float64(0) {
		t.Fatal(w.Body.String())
	}
	expect(t, f.call(t, "PATCH", "/items/"+one.ID, `{"risk_level":"critical","goal":"human","result_summary":"result"}`, "user"), 200)
	expect(t, f.call(t, "PATCH", "/items/"+one.ID, `{"risk_level":"bad"}`, "user"), 400)
	expect(t, f.call(t, "POST", "/items/"+one.ID+"/edges", `{"to_item_id":"`+foreign.ID+`","relation":"reviews"}`, "user"), 404)
	expect(t, f.call(t, "POST", "/items/"+one.ID+"/edges", `{"to_item_id":"`+two.ID+`","relation":"reviews"}`, "user"), 200)
	expect(t, f.call(t, "POST", "/items/"+foreign.ID+"/approvals", `{}`, "user"), 404)
	w = f.call(t, "POST", "/items/"+one.ID+"/approvals", `{"reason":"ship?"}`, "user")
	expect(t, w, 200)
	var ap workgraph.WorkApproval
	if json.Unmarshal(w.Body.Bytes(), &ap) != nil || ap.RequestedBy != f.user.ID || ap.Status != workgraph.ApprovalPending {
		t.Fatal(w.Body.String())
	}
	expect(t, f.call(t, "POST", "/approvals/"+ap.ID+"/decide", `{"decision":"pending"}`, "user"), 400)
	w = f.call(t, "POST", "/approvals/"+ap.ID+"/decide", `{"decision":"approve","note":"yes"}`, "user")
	expect(t, w, 200)
	if json.Unmarshal(w.Body.Bytes(), &ap) != nil || ap.Status != workgraph.ApprovalApproved || ap.DecidedBy == nil || *ap.DecidedBy != f.user.ID {
		t.Fatal(w.Body.String())
	}
	expect(t, f.call(t, "POST", "/approvals/"+ap.ID+"/decide", `{"decision":"reject"}`, "user"), 409)
	expect(t, f.call(t, "GET", "/graph", "", "viewer"), 200)
	audits, e := f.svc.Repo().EventsFor(context.Background(), one.ID, 100)
	if e != nil || len(audits) != 5 {
		t.Fatal(audits, e)
	}
	var published []events.WorkGraphUpdated
	for {
		event, err := f.sub.TryRecv()
		if errors.Is(err, events.ErrEmpty) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		v, ok := event.(events.WorkGraphUpdated)
		if !ok {
			t.Fatalf("wrong event %T", event)
		}
		published = append(published, v)
	}
	if len(published) != 7 {
		t.Fatalf("source graph publications %d: %#v", len(published), published)
	}
	if last := published[len(published)-1]; last.WorkspaceID != f.ws || last.ItemID != one.ID || last.Kind != string(one.Kind) || last.Status != string(one.Status) {
		t.Fatal(last)
	}
	head := f.call(t, "HEAD", "/summary", "", "user")
	expect(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD", head.Header(), head.Body.String())
	}
}
func TestSourceAuthenticationFeatureWorkspaceAndCredentialClassBeforeExtraction(t *testing.T) {
	f := fixture(t)
	item := f.item(t, workgraph.KindReview, "r", "review", f.ws)
	for _, who := range []string{"none", "denied", "outsider"} {
		status := 403
		if who == "none" {
			status = 401
		}
		expect(t, f.call(t, "GET", "/items?limit=invalid", "", who), func() int {
			if who == "outsider" {
				return 400
			}
			return status
		}())
	}
	expect(t, f.call(t, "GET", "/summary", "", "outsider"), 403)
	expect(t, f.call(t, "PATCH", "/items/"+item.ID, `{}`, "viewer"), 403)
	expect(t, f.call(t, "PATCH", "/items/"+item.ID, `{"goal":3}`, "viewer"), 403)
	expect(t, f.call(t, "PATCH", "/items/"+item.ID, `{"goal":3}`, "user"), 422)
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.ws, Kind: sessionmodel.Agent, Provider: "claude", Title: "managed", CWD: "/private", CreatedBy: f.root.ID, Meta: json.RawMessage(`{"read_only":false}`)})
	if e != nil {
		t.Fatal(e)
	}
	agent, _, e := f.tokens.IssueSessionAPIToken(context.Background(), f.root.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	f.bearers["agent"] = agent
	expect(t, f.call(t, "POST", "/approvals/absent/decide", `{`, "agent"), 403)
	expect(t, f.call(t, "PATCH", "/items/"+item.ID, `{"goal":"agent permitted annotation"}`, "agent"), 200)
	if e = sessionsrepo.New(f.store).MergeMeta(context.Background(), row.ID, json.RawMessage(`{"read_only":true}`)); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "PATCH", "/items/"+item.ID, `{`, "agent"), 403)
	share, _, e := f.tokens.IssueShareToken(context.Background(), f.root.ID, row.ID, auth.Viewer, 60, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.bearers["share"] = share
	expect(t, f.call(t, "GET", "/summary", "", "share"), 403)
	mcp, e := f.tokens.IssueMCPToken(context.Background(), f.root.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	f.bearers["mcp"] = mcp
	expect(t, f.call(t, "GET", "/summary", "", "mcp"), 403)
}
func TestMissingTrueBackfillAndUsageHostFailsBeforeMutation(t *testing.T) {
	f := fixture(t)
	item := f.item(t, workgraph.KindSession, "s", "session", f.ws)
	before, e := f.svc.Repo().GetItem(context.Background(), f.ws, item.ID)
	if e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "POST", "/backfill", "", "user"), 409)
	expect(t, f.call(t, "GET", "/items/"+item.ID, "", "user"), 409)
	after, e := f.svc.Repo().GetItem(context.Background(), f.ws, item.ID)
	if e != nil || after.CostSoFar != before.CostSoFar || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatal(after, e)
	}
}

func TestSourceQueryBodyAndRouterContracts(t *testing.T) {
	f := fixture(t)
	item := f.item(t, workgraph.KindReview, "contract", "contract", f.ws)
	for _, tc := range []struct{ query, detail string }{
		{"limit=", "cannot parse integer from empty string"},
		{"limit=9223372036854775808", "number too large to fit in target type"},
		{"limit=-9223372036854775809", "number too small to fit in target type"},
		{"limit=1&limit=2", "duplicate field `limit`"},
		{"q=one&q=two", "duplicate field `q`"},
	} {
		w := f.call(t, "GET", "/items?"+tc.query, "", "user")
		expect(t, w, 400)
		if !strings.Contains(w.Body.String(), tc.detail) || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
			t.Fatal(tc, w.Body.String(), w.Header())
		}
	}
	for _, tail := range []string{"/items?limit=-9223372036854775808", "/graph?limit=9223372036854775807", "/items?q=%FF&ignored=1&ignored=2"} {
		expect(t, f.call(t, "GET", tail, "", "user"), 200)
	}
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{`, 400}, {`{"goal":true}`, 422}, {`{"goal":"one","goal":"two"}`, 422},
		{`{"risk_level":null,"goal":null,"unknown":{"nested":1}}`, 200},
		{`[null,"sequence goal",null]`, 200},
	} {
		expect(t, f.call(t, "PATCH", "/items/"+item.ID, tc.body, "user"), tc.status)
	}
	row, e := f.svc.Repo().GetItem(context.Background(), f.ws, item.ID)
	if e != nil || row.Goal == nil || *row.Goal != "sequence goal" {
		t.Fatal(row, e)
	}
	expect(t, f.call(t, "POST", "/items/"+item.ID+"/edges", `{"relation":"blocks"}`, "user"), 422)
	expect(t, f.call(t, "POST", "/items/"+item.ID+"/approvals", `{}`, "user"), 200)
	expect(t, f.call(t, "GET", "/items/%FF", "", "user"), 400)
	for _, tc := range []struct {
		method, tail string
		status       int
		allow        string
	}{
		{"GET", "/items/", 404, ""}, {"GET", "/unknown", 404, ""},
		{"POST", "/summary", 405, "GET,HEAD"}, {"DELETE", "/items/" + item.ID, 405, "GET,HEAD,PATCH"},
	} {
		w := f.call(t, tc.method, tc.tail, "", "none")
		expect(t, w, tc.status)
		if w.Body.Len() != 0 || w.Header().Get("Allow") != tc.allow {
			t.Fatal(w.Body.String(), w.Header())
		}
	}
}

func TestGrantAndWorkspaceChangesAreReadForEveryRequest(t *testing.T) {
	f := fixture(t)
	ctx := context.Background()
	expect(t, f.call(t, "GET", "/summary", "", "viewer"), 200)
	if e := access.NewGrantsRepo(f.store).SetGrants(ctx, f.viewer.ID, []access.Grant{{Feature: access.MissionControl, Capability: access.None}}); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "GET", "/summary", "", "viewer"), 403)
	if e := access.NewGrantsRepo(f.store).SetGrants(ctx, f.viewer.ID, []access.Grant{{Feature: access.MissionControl, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	item := f.item(t, workgraph.KindReview, "role", "role", f.ws)
	expect(t, f.call(t, "PATCH", "/items/"+item.ID, `{}`, "viewer"), 403)
	if e := workspaces.New(f.store).SetMember(ctx, f.ws, f.viewer.ID, workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "PATCH", "/items/"+item.ID, `{}`, "viewer"), 200)
	if e := workspaces.New(f.store).SetMember(ctx, f.ws, f.viewer.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	expect(t, f.call(t, "PATCH", "/items/"+item.ID, `{}`, "viewer"), 403)
}
