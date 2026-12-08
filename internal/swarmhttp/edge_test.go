package swarmhttp

import (
	"context"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func TestSwarmPathKnownJSONAndWorkspaceGuardOrder(t *testing.T) {
	w := httpFixture(t)
	if r := w.request(t, "GET", "/api/v1/swarm/swarms/%FF", "", w.root); r.Code != 400 || r.Body.String() != "Invalid URL: Invalid UTF-8 in `sid`" {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := w.request(t, "PATCH", "/api/v1/swarm/swarms/not-present", `{"max_cost_usd":false}`, w.editor); r.Code != 422 {
		t.Fatal("typed extractor precedes row lookup", r.Code, r.Body.String())
	}
	foreign, e := workspaces.New(w.options.Runtime.Bindings().Store).Create(context.Background(), "Private foreign workspace", t.TempDir(), w.root.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + foreign.ID + "/swarm/swarms"
	if r := w.request(t, "POST", path, `{`, w.editor); r.Code != 400 {
		t.Fatal("JSON precedes handler workspace role", r.Code, r.Body.String())
	}
	if r := w.request(t, "POST", path, `{"name":"refused"}`, w.editor); r.Code != 403 {
		t.Fatal("actual workspace role still required", r.Code, r.Body.String())
	}
	r := httptest.NewRequest("GET", "/api/v1/swarm/presets", nil)
	r.Header.Set("Authorization", "Bearer "+w.tokens[w.root.ID])
	out := httptest.NewRecorder()
	w.handler.ServeHTTP(out, r)
	if out.Code != 200 || !strings.Contains(out.Body.String(), "slug") {
		t.Fatal(out.Code, out.Body.String())
	}
}
func TestSwarmHTTPRejectsForeignActualAuthorities(t *testing.T) {
	w := httpFixture(t)
	foreign, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "foreign.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	for _, change := range []func(*Options){func(o *Options) { o.Auth = auth.New(foreign) }, func(o *Options) { o.RepoReader = NewNeutralRepoReader(foreign) }, func(o *Options) { o.Guard = nil }, func(o *Options) { o.Runtime = nil }} {
		o := w.options
		change(&o)
		if _, e := New(o); e == nil {
			t.Fatal("accepted foreign or missing actual authority")
		}
	}
	if live := w.options.Runtime.Bindings().Manager.LiveCount(); live != 0 {
		t.Fatal("HTTP constructor launched process", live)
	}
}
