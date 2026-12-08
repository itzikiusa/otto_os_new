package activityhttp

import (
	"context"
	"net/http/httptest"
	"otto/internal/activityruntime"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/notifications"
	"otto/internal/proof"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
)

func fullFixture(t *testing.T) (*FullHandler, *sourceIsolation) {
	t.Helper()
	f := sourceIsolationFixture(t, map[string]string{"alice": "editor", "bob": "editor"})
	b, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(b.Close)
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), b, nil, sessionmanager.Options{Home: t.TempDir(), Activity: f.repo})
	p, e := proof.New(proof.Options{Store: f.store, Events: b})
	if e != nil {
		t.Fatal(e)
	}
	gate, e := activityruntime.NewProofGate(activityruntime.ProofGateOptions{Lifecycle: context.Background(), Store: f.store, Proof: p, GitStore: gitservice.NewStore(f.store), Events: b, Environment: []string{}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { gate.Close(context.Background()) })
	nr, e := notifications.New(f.store)
	if e != nil {
		t.Fatal(e)
	}
	n, e := notifications.NewService(nr, b)
	if e != nil {
		t.Fatal(e)
	}
	svc, e := activityruntime.NewService(activityruntime.ServiceOptions{Lifecycle: context.Background(), Store: f.store, Manager: f.manager, Events: b, ProofGate: gate, Notifications: n})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { svc.Close(context.Background()) })
	h, e := NewFull(FullOptions{Options: f.options(), Service: svc})
	if e != nil {
		t.Fatal(e)
	}
	return h, f
}
func TestSourceActivityIsolationWrites(t *testing.T) {
	h, f := fullFixture(t)
	sid := f.session(t, "alice")
	for _, tc := range []struct {
		method, kind, body string
		line               int
	}{{"POST", "trail", `{"summary":"injected by bob"}`, 445}, {"PUT", "tasks", `{"tasks":[]}`, 459}} {
		f.actor = auth.Context{EffectiveUser: identity.User{ID: "bob"}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(tc.method, "/api/v1/workspaces/ws1/sessions/"+sid+"/"+tc.kind, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(w, r)
		sourceIsolationPredicate(t, tc.line, w.Code == 403)
	}
	for _, user := range []identity.User{{ID: "alice"}, {ID: "root", IsRoot: true}} {
		f.actor = auth.Context{EffectiveUser: user}
		for _, tc := range []struct {
			method, kind, body string
			line               int
		}{{"POST", "trail", `{"summary":"own note"}`, 492}, {"PUT", "tasks", `{"tasks":[]}`, 506}} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(tc.method, "/api/v1/workspaces/ws1/sessions/"+sid+"/"+tc.kind, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			h.ServeHTTP(w, r)
			sourceIsolationPredicate(t, tc.line, w.Code != 403)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
		}
	}
}
func TestFullActivityPublicIngestExtractsBeforeSilentTokenGate(t *testing.T) {
	h, f := fullFixture(t)
	sid := f.session(t, "alice")
	for _, path := range []string{ClaudeIngestPath, CodexIngestPath} {
		for _, tc := range []struct {
			body, content string
			want          int
		}{{`{}`, "application/json", 204}, {`null`, "application/json", 204}, {`{`, "application/json", 400}, {`{}`, "text/plain", 415}} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", tc.content)
			r.Header.Set("X-Otto-Session", sid)
			r.Header.Set("X-Otto-Token", "wrong-token")
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatal(path, tc, w.Code, w.Body.String())
			}
		}
	}
	rows, e := f.repo.ListTrail(context.Background(), sid, 500)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
func TestFullTasksSourceShapeAndStatusFallback(t *testing.T) {
	h, f := fullFixture(t)
	sid := f.session(t, "alice")
	f.actor = auth.Context{EffectiveUser: identity.User{ID: "alice"}}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("PUT", "/api/v1/workspaces/ws1/sessions/"+sid+"/tasks", strings.NewReader(`{"tasks":[{"title":"real","status":"future","TITLE":"wrong"}]}`))
	r.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	rows, e := f.repo.ListTasks(context.Background(), sid)
	if e != nil || len(rows) != 1 || rows[0].Title != "real" || string(rows[0].Status) != "pending" {
		t.Fatal(rows, e)
	}
}

func TestFullTasksSourceSerdeAndExtractionOrder(t *testing.T) {
	h, f := fullFixture(t)
	sid := f.session(t, "alice")
	f.actor = auth.Context{EffectiveUser: identity.User{ID: "alice"}}
	path := "/api/v1/workspaces/ws1/sessions/" + sid + "/tasks"
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`[[[null,"tuple","pending"]]]`, 200},
		{`{"tasks":null}`, 422},
		{`{"tasks":[{"title":"t","status":"pending","status":"completed"}]}`, 422},
		{`{"tasks":[{"title":"t"}]}`, 422},
		{`{"tasks":[{"TITLE":"t","status":"pending"}]}`, 422},
	} {
		r := httptest.NewRequest("PUT", path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	f.actor = auth.Context{EffectiveUser: identity.User{ID: "bob"}}
	r := httptest.NewRequest("PUT", path, strings.NewReader(`{"tasks":true}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 422 {
		t.Fatal("source JSON extractor before owner", w.Code, w.Body.String())
	}
}
