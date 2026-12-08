//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/activityhttp"
	"otto/internal/activityrepo"
	"otto/internal/gitservice"
	"otto/internal/notifications"
	"otto/internal/proof"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
)

func TestActivityFullHostActualOwnersTasksAndPublicIngest(t *testing.T) {
	f := newProofHostFixture(t)
	ctx := context.Background()
	repo := activityrepo.New(f.store)
	sessions := sessionsrepo.New(f.store)
	m := sessionmanager.New(sessions, f.bus, nil, sessionmanager.Options{Activity: repo, Home: t.TempDir(), DataDir: t.TempDir()})
	p, e := proof.New(proof.Options{Store: f.store, Events: f.bus})
	if e != nil {
		t.Fatal(e)
	}
	nr, e := notifications.New(f.store)
	if e != nil {
		t.Fatal(e)
	}
	n, e := notifications.NewService(nr, f.bus)
	if e != nil {
		t.Fatal(e)
	}
	r, e := composeActivityFull(ctx, f.store, f.tokens, f.policy, m, activityFullOptions{Proof: p, GitStore: gitservice.NewStore(f.store), Notifications: n, Events: f.bus, Environment: []string{}})
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	h := dispatchActivityFull(http.NotFoundHandler(), r)
	a, e := f.tokens.Authenticate(ctx, f.token)
	if e != nil {
		t.Fatal(e)
	}
	s, e := sessions.Create(ctx, sessionsrepo.NewSession{WorkspaceID: f.workspace, Kind: sessionmodel.Agent, CreatedBy: a.EffectiveUser.ID, Provider: "fixture-not-started", Title: "actual", CWD: t.TempDir(), Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + f.workspace + "/sessions/" + s.ID
	if w := f.call(h, "PUT", base+"/tasks", `{"tasks":[{"title":"real pending","status":"pending"}]}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	rows, e := repo.ListTasks(ctx, s.ID)
	if e != nil || len(rows) != 1 || rows[0].Title != "real pending" {
		t.Fatal(rows, e)
	}
	for _, path := range []string{activityhttp.ClaudeIngestPath, activityhttp.CodexIngestPath} {
		req := httptest.NewRequest("POST", path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer invalid-bearer-is-ignored")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 204 {
			t.Fatal("public source token gate", path, w.Code, w.Body.String())
		}
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = repo.ListTasks(ctx, s.ID); e != nil {
		t.Fatal("borrowed repository closed", e)
	}
	if _, e = n.Repo().GetSettings(ctx); e != nil {
		t.Fatal("borrowed notifications closed", e)
	}
	w := f.call(h, "PUT", base+"/tasks", `{"tasks":[]}`)
	if w.Code != 503 {
		t.Fatal("closed owner admitted", w.Code)
	}
}
