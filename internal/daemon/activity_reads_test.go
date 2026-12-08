package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/activityrepo"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"testing"
)

func TestActivityReadHostActualTrailAndSourceHeadAxis(t *testing.T) {
	f := newProofHostFixture(t)
	repo := activityrepo.New(f.store)
	sessions := sessionsrepo.New(f.store)
	m := sessionmanager.New(sessions, f.bus, nil, sessionmanager.Options{Activity: repo, Home: t.TempDir(), DataDir: t.TempDir()})
	r, e := composeActivityReadRoutes(context.Background(), f.store, f.tokens, f.policy, m)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	h := dispatchActivityReads(http.NotFoundHandler(), r)
	a, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	s, e := sessions.Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.workspace, Kind: sessionmodel.Agent, CreatedBy: a.EffectiveUser.ID, Provider: "fixture-not-started", Title: "actual", CWD: t.TempDir(), Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + f.workspace + "/sessions/" + s.ID
	if w := f.call(h, "POST", base+"/trail", `{"summary":"actual host note"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	rows, e := repo.ListTrail(context.Background(), s.ID, 500)
	if e != nil || len(rows) != 1 || rows[0].Summary != "actual host note" {
		t.Fatal(rows, e)
	}
	for _, suffix := range []string{"/trail", "/tasks"} {
		if w := f.call(h, "GET", base+suffix, ""); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	editor, e := identity.New(f.store).Create(context.Background(), "activity-reader", "privatehash", "Reader", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec("INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,'editor')", f.workspace, editor.ID); e != nil {
		t.Fatal(e)
	}
	if e = f.policy.grants.SetGrants(context.Background(), editor.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	call := func(method string) *httptest.ResponseRecorder {
		req := f.request(method, base+"/trail", "")
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, auth.Context{EffectiveUser: editor}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := call("GET"); w.Code != 403 {
		t.Fatal("ownerprivacy", w.Code)
	}
	if w := call("HEAD"); w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal("literalGETfeatureaxis", w.Code, w.Body.String())
	}
	if w := f.call(h, "PUT", base+"/tasks", `{"tasks":[]}`); w.Code != 405 {
		t.Fatal("notyetproofboundPUT", w.Code)
	}
}
