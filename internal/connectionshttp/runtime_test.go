package connectionshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"testing"
)

func TestRuntimeAbsentNeverFakeSuccessOrRecency(t *testing.T) {
	f := setup(t)
	c := create(t, f)
	w := req(t, f, "POST", "/connections/"+c.ID+"/open", `{"workspace_id":"w"}`)
	if w.Code != 500 {
		t.Fatal("missing engine fabricated success", w.Code, w.Body.String())
	}
	stored, e := f.repo.Get(context.Background(), c.ID)
	if e != nil || stored.LastOpenedAt != nil {
		t.Fatal("failed open stamped", e)
	}
	w = req(t, f, "POST", "/connections/"+c.ID+"/test", "")
	if w.Code != 500 {
		t.Fatal("missing test engine success", w.Code)
	}
	w = req(t, f, "POST", "/connections/"+c.ID+"/open", "")
	if w.Code != 400 {
		t.Fatal("global open missing workspace", w.Code)
	}
}
func TestSuccessfulOpenStampPinAndActualSecretHook(t *testing.T) {
	f := setup(t)
	c := create(t, f)
	var gotSecret, gotWorkspace string
	h, e := New(Options{Repo: f.repo, Secrets: f.secret, Policy: f.p, Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Validate: func(connectionsrepo.ConnectionKind, json.RawMessage, bool) error { return nil }, Open: func(_ context.Context, _ auth.Context, _ connectionsrepo.Connection, ws string, _ *string, secret *string) (json.RawMessage, error) {
		gotWorkspace = ws
		if secret != nil {
			gotSecret = *secret
		}
		return json.RawMessage(`{"id":"fixture-session"}`), nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	w := req(t, f, "POST", "/connections/"+c.ID+"/open", `{"workspace_id":"w","title":"Title"}`)
	if w.Code != 200 || gotSecret != "private-old" || gotWorkspace != "w" {
		t.Fatal(w.Code, gotWorkspace)
	}
	stored, e := f.repo.Get(context.Background(), c.ID)
	if e != nil || stored.LastOpenedAt == nil {
		t.Fatal("successful open not stamped", e)
	}
	pinned := conn(t, req(t, f, "PATCH", "/connections/"+c.ID+"/pin", `{"pinned":true}`))
	if !pinned.Pinned {
		t.Fatal("pin not persisted")
	}
	f.p.deny["resource:discover"] = true
	w = req(t, f, "PATCH", "/connections/"+c.ID+"/pin", `{"pinned":false}`)
	if w.Code != 403 {
		t.Fatal("pin bypassed resource discover", w.Code)
	}
}
func TestRuntimeGovernedNonRootDBAndConfigureRestrictions(t *testing.T) {
	f := setup(t)
	c := create(t, f)
	f.p.enforced = true
	f.a.EffectiveUser.ID = "other"
	f.a.EffectiveUser.IsRoot = false
	w := req(t, f, "POST", "/connections/"+c.ID+"/open", `{"workspace_id":"w"}`)
	if w.Code != 403 {
		t.Fatal("governed DB shell allowed", w.Code)
	}
	w = req(t, f, "PATCH", "/connections/"+c.ID, `{"name":"New","kind":"postgres","params":{"host":"changed","user":"user"}}`)
	if w.Code != 403 {
		t.Fatal("nonroot identity changed", w.Code)
	}
	w = req(t, f, "PATCH", "/connections/"+c.ID, `{"name":"New","kind":"ssh","params":{"host":"host"}}`)
	if w.Code != 400 {
		t.Fatal("kind changed", w.Code)
	}
}
func TestNewRequiresAllSecurityDependencies(t *testing.T) {
	if _, e := New(Options{}); e == nil {
		t.Fatal("missing dependencies accepted")
	}
	f := setup(t)
	_, e := New(Options{Repo: f.repo, Secrets: f.secret, Policy: f.p, Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }})
	if e == nil {
		t.Fatal("validator bypass")
	}
}
