package designhallhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/designassist"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/memory"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/sourcetemp"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

func assistFixture(t *testing.T) (*fixture, *AssistHandler, *designassist.Runtime) {
	t.Helper()
	f := setup(t)
	ctx := context.Background()
	home := t.TempDir()
	bus, e := events.NewBus(256)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	f.service = designhall.NewService(f.service.Store(), f.service.DataDir(), bus)
	opts := f.h.o
	opts.Service = f.service
	f.h, e = New(opts)
	if e != nil {
		t.Fatal(e)
	}
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(f.s), bus, providers, sessionmanager.Options{Home: home, DataDir: t.TempDir(), IngestBase: "http://127.0.0.1:1", Isolated: true})
	runs := agentrun.NewService(manager)
	runs.Close(ctx)
	resolver, e := providerresolve.New(f.s, providers)
	if e != nil {
		t.Fatal(e)
	}
	mem, e := memory.New(f.s)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(mem.Close)
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "absent-agent"), Home: home, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close()
	producer, e := improve.NewRealProposalProducer(orchestrator.NewOrchestrator(runner))
	if e != nil {
		t.Fatal(e)
	}
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: f.s, Events: bus, Home: home, LibraryRoot: t.TempDir(), Producer: producer})
	if e != nil {
		t.Fatal(e)
	}
	engine, e := improve.NewEngine(ctx, improve.EngineOptions{Feedback: feedback})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { engine.Close(ctx) })
	roots := sourcetemp.Roots{Standard: t.TempDir(), UTF8: t.TempDir()}
	runtime, e := designassist.New(ctx, designassist.Options{Store: f.s, Events: bus, Design: f.service, Roles: access.NewRoleChecker(f.s), Workspaces: workspaces.New(f.s), ProductRepo: productrepo.New(f.s), Improve: engine, Memory: mem, Manager: manager, Runs: runs, Providers: providers, Resolver: resolver, Home: home, Trust: sessionmanager.NewTrustStore(home), Temps: &roots})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { runtime.Close(ctx) })
	h, e := NewAssist(f.h, runtime)
	if e != nil {
		t.Fatal(e)
	}
	return f, h, runtime
}
func assistRequest(f *fixture, h *AssistHandler, user, method, path, body, media string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://owned/api/v1"+path, strings.NewReader(body))
	if user != "" {
		r.Header.Set("Authorization", "Bearer "+f.tokens[user])
	}
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestAssistHTTPActualRuntimeRoutesBodiesRolesAndNoFakeSuccess(t *testing.T) {
	f, h, runtime := assistFixture(t)
	saved, e := f.service.CreateArtifact(context.Background(), designhall.CreateInput{WorkspaceID: "w1", Format: "html", Title: "Assist", Content: []byte("<p>base</p>"), CreatedBy: f.users["editor"], Author: designhall.UserAuthor(f.users["editor"])})
	if e != nil {
		t.Fatal(e)
	}
	path := "/design/artifacts/" + saved.Artifact.ID
	for _, tc := range []struct {
		user, method, path, body, media string
		status                          int
	}{
		{"", "GET", path + "/assist", "", "", 401},
		{"viewer", "GET", path + "/assist", "", "", 200},
		{"viewer", "HEAD", path + "/assist", "", "", 403},
		{"editor", "HEAD", path + "/assist", "", "", 200},
		{"editor", "DELETE", path + "/assist", "", "", 405},
		{"viewer", "POST", path + "/assist", `{"prompt":"x"}`, "application/json", 403},
		{"editor", "POST", path + "/assist", `{"prompt":"x"}`, "text/plain", 415},
		{"editor", "POST", path + "/assist", `{"prompt":1,"prompt":"x"}`, "application/json", 422},
		{"editor", "POST", path + "/assist", `{"prompt":"x","references":null}`, "application/json", 422},
		{"editor", "POST", path + "/variants", `{"prompt":"x","n":null}`, "application/json", 422},
		{"editor", "POST", path + "/variants", `{"prompt":"x","n":0}`, "application/json", 400},
		{"editor", "POST", path + "/assist", `{"prompt":"x","provider":"claude"}`, "application/json", 202},
		{"viewer", "GET", path + "/variants", "", "", 200},
		{"viewer", "GET", "/design/learned?workspace_id=w1", "", "", 200},
		{"editor", "GET", "/design/learned", "", "", 400},
		{"editor", "GET", "/design/learned?workspace_id=w1&workspace_id=w1", "", "", 400},
		{"viewer", "POST", "/design/learned/extract", `{"workspace_id":"w1"}`, "application/json", 403},
		{"editor", "POST", "/design/learned/extract", `{"workspace_id":"w1"}`, "application/json", 200},
	} {
		w := assistRequest(f, h, tc.user, tc.method, tc.path, tc.body, tc.media)
		if w.Code != tc.status {
			t.Fatalf("%+v => %d %s", tc, w.Code, w.Body.String())
		}
		if tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal("HEAD body", w.Body.String())
		}
		if tc.status == 202 {
			var turn designassist.Turn
			if e = json.Unmarshal(w.Body.Bytes(), &turn); e != nil || turn.Status != "failed" || turn.Error == nil || !strings.Contains(*turn.Error, "closed") {
				t.Fatal(turn, e)
			}
		}
	}
	if _, e = NewAssist(f.h, nil); e == nil {
		t.Fatal("nil runtime accepted")
	}
	if _, e = NewAssist(nil, runtime); e == nil {
		t.Fatal("nil handler accepted")
	}
	var n int
	if e = f.s.Reader.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if h.Handles(httptest.NewRequest(http.MethodGet, "http://owned/api/v1/design/artifacts/x/assist/", nil)) {
		t.Fatal("trailing path claimed")
	}
}

func TestAssistHTTPSourceOptionalJSONAndCredentialCeilings(t *testing.T) {
	f, h, runtime := assistFixture(t)
	ctx := context.Background()
	a, e := f.service.CreateArtifact(ctx, designhall.CreateInput{WorkspaceID: "w1", Format: "html", Title: "Optional accept", Content: []byte("<p>base</p>"), CreatedBy: f.users["editor"], Author: designhall.UserAuthor(f.users["editor"])})
	if e != nil {
		t.Fatal(e)
	}
	v, e := f.service.CommitVariant(ctx, a.Artifact, []byte("<p>chosen</p>"), "optional", 1, a.Artifact.HeadVersionID, designhall.UserAuthor(f.users["editor"]), "chosen", json.RawMessage(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	path := "/design/artifacts/" + a.Artifact.ID
	for _, body := range []string{"null", ""} {
		w := assistRequest(f, h, "editor", "POST", path+"/variants/"+v.ID+"/accept", body, "application/json")
		want := 422
		if body == "" {
			want = 400
		}
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := assistRequest(f, h, "editor", "POST", path+"/variants/"+v.ID+"/accept", "this is not JSON", "text/plain")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	fresh, e := f.service.Store().RequireArtifact(ctx, a.Artifact.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, b, e := f.service.HeadContent(ctx, fresh)
	if e != nil || string(b) != "<p>chosen</p>" {
		t.Fatal(string(b), e)
	}
	readonly := sessionToken(t, f, "root", `{"read_only":true}`)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{{"GET", path + "/assist", "", 200}, {"POST", path + "/assist", "malformed", 403}, {"POST", "/design/learned/extract", "malformed", 403}} {
		w := assistRequest(f, h, readonly, tc.method, tc.path, tc.body, "application/json")
		if w.Code != tc.status {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	w = assistRequest(f, h, "editor", "POST", path+"/assist", strings.Repeat("x", (2<<20)+1), "application/json")
	if w.Code != 413 {
		t.Fatal(w.Code, w.Body.String())
	}
	// The shared serde schema must reject the first typed error before reading
	// later malformed syntax, matching the source streaming deserializer.
	w = assistRequest(f, h, "editor", "POST", path+"/assist", `{"prompt":false,"later":[`, "application/json")
	if w.Code != 422 || !strings.Contains(w.Body.String(), "invalid type: boolean `false`, expected a string") {
		t.Fatal(w.Code, w.Body.String())
	}
	opts := f.h.o
	opts.Service = designhall.NewService(f.service.Store(), f.service.DataDir(), f.service.Bus())
	foreign, e := New(opts)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = NewAssist(foreign, runtime); e == nil {
		t.Fatal("different Design authority accepted")
	}
	// Source serde accepts positional struct input. The actual closed runner
	// still returns a failed turn; this never synthesizes successful output.
	w = assistRequest(f, h, "editor", "POST", path+"/assist", `["x",null,null,[],"claude",null]`, "application/json")
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	// Missing n uses source default3; these are actual joined closed-runner jobs.
	w = assistRequest(f, h, "editor", "POST", path+"/variants", `{"prompt":"x","provider":"claude"}`, "application/json")
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	var run designassist.VariantRun
	if e = json.Unmarshal(w.Body.Bytes(), &run); e != nil || len(run.Turns) != 3 {
		t.Fatal(run, e)
	}
	if e = runtime.Close(ctx); e != nil {
		t.Fatal(e)
	}
}
