package skillshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/skillreview"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHTTPActualStaticReviewAndTypedUnavailableBoundary(t *testing.T) {
	_, o, user, ws := fixture(t)
	ctx := context.Background()
	home := t.TempDir()
	bus, e := events.NewBus(128)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	reg := meta.NewRegistry(nil, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(o.Store), bus, reg, sessionmanager.Options{Home: home, DataDir: t.TempDir(), PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		panic("static HTTP review attempted provider")
	})})
	turns := agentrun.NewService(manager)
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "never-execute"), Home: home, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close()
	t.Cleanup(func() { turns.Close(ctx); manager.ShutdownForRestart(ctx) })
	resolver, e := providerresolve.New(o.Store, reg)
	if e != nil {
		t.Fatal(e)
	}
	library := contextengine.NewLibrary(t.TempDir())
	skillDir, _ := library.SkillDir("fixture")
	if e = os.MkdirAll(skillDir, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: fixture\ndescription: Use when testing private source parity\n---\n# Steps\nRead the input.\n"), 0600); e != nil {
		t.Fatal(e)
	}
	runtime, e := skillreview.NewRuntime(ctx, skillreview.RuntimeOptions{Store: o.Store, Reviews: skillrepo.NewReviews(o.Store), Workspaces: workspaces.New(o.Store), Roles: o.Roles, Manager: manager, Turns: turns, Orchestrator: orchestrator.NewOrchestrator(runner), Registry: reg, Resolver: resolver, Library: library, Trust: sessionmanager.NewTrustStore(home), Events: bus, Home: home, TempDir: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := runtime.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	o.Review = runtime
	h, e := New(o)
	if e != nil {
		t.Fatal(e)
	}
	if len(h.ActiveBindings()) != 14 {
		t.Fatal("concrete initial14 bindings", len(h.ActiveBindings()))
	}
	w := request(h, "POST", "/api/v1/workspaces/"+ws+"/skill-reviews", `{"skill_name":"fixture","agent_mode":"static"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var row skillmodel.SkillReview
	if e = json.Unmarshal(w.Body.Bytes(), &row); e != nil {
		t.Fatal(e)
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if e = runtime.Wait(wait, row.ID); e != nil {
		t.Fatal(e)
	}
	w = request(h, "GET", "/api/v1/skill-reviews/"+row.ID, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = json.Unmarshal(w.Body.Bytes(), &row); e != nil {
		t.Fatal(e)
	}
	if row.Status != "done" || row.StaticReport == nil || len(row.Agents) != 0 {
		t.Fatal(row)
	}
	var count int
	if e = o.Store.Reader.QueryRow("SELECT count(*) FROM sessions").Scan(&count); e != nil || count != 0 {
		t.Fatal("static review created session", count, e)
	}
	path := "/api/v1/skill-reviews/" + row.ID + "/agents/%2B18446744073709551615/retry"
	w = request(h, "POST", path, "")
	if w.Code != 404 || !strings.Contains(w.Body.String(), "18446744073709551615") || w.Header().Get("Content-Type") != "application/json" {
		t.Fatal("source usize width/extractor", w.Code, w.Body.String())
	}
	w = request(h, "POST", "/api/v1/skill-reviews/"+row.ID+"/agents/18446744073709551616/retry", "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	sid := "private-bound-session"
	o.Resolve = func(*http.Request) (auth.Context, error) {
		return auth.Context{EffectiveUser: user, ManagedSessionID: &sid}, nil
	}
	h, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	w = request(h, "POST", "/api/v1/skill-reviews/"+row.ID+"/apply", "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "cannot administer") {
		t.Fatal("admin class must precede malformed JSON", w.Code, w.Body.String())
	}
	o.Resolve = func(*http.Request) (auth.Context, error) { return auth.Context{EffectiveUser: user}, nil }
	h, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	w = request(h, "DELETE", "/api/v1/skill-reviews/"+row.ID, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(h, "GET", "/api/v1/skill-reviews/"+row.ID, "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e = New(Options{}); e == nil {
		t.Fatal("missing actual dependencies accepted")
	}
}
