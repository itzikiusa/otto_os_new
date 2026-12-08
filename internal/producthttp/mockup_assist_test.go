package producthttp

import (
	"context"
	"net/http/httptest"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/product"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
)

func TestMockupHTTPActualHostAuthExtractionAndEditorBeforeTarget(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	ctx := context.Background()
	bus, _ := events.NewBus(32)
	defer bus.Close()
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	home := t.TempDir()
	m := sessionmanager.New(sessionsrepo.New(f.store), bus, registry, sessionmanager.Options{Home: home, DataDir: t.TempDir(), Isolated: true})
	defer m.ShutdownAll(ctx)
	turns := agentrun.NewService(m)
	defer turns.Close(ctx)
	host, e := product.NewAgentHost(product.AgentHostOptions{Store: f.store, Repository: f.repo, Manager: m, Turns: turns, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	runtime, e := product.NewRuntime(product.RuntimeOptions{Service: f.service, Host: host, Library: contextengine.NewLibrary(t.TempDir()), Home: home, TempDir: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	defer runtime.Close(ctx)
	media, e := product.NewMediaService(product.MediaOptions{Store: f.store, Repository: f.repo, Events: bus, DataDir: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	resolver, _ := providerresolve.New(f.store, registry)
	assist, e := product.NewMockupAssist(product.MockupAssistOptions{Runtime: runtime, Media: media, Providers: resolver, Registry: registry})
	if e != nil {
		t.Fatal(e)
	}
	options := f.h.o
	options.MockupAssist = assist
	f.h, e = New(options)
	if e != nil {
		t.Fatal(e)
	}
	for _, q := range []struct {
		who, method, body, typ string
		status                 int
	}{{"", "POST", `{"prompt":"x"}`, "application/json", 401}, {"alice", "POST", `{}`, "application/json", 422}, {"alice", "POST", `{"prompt":"x"}`, "text/plain", 415}, {"alice", "POST", `{"prompt":"x","format":"weird"}`, "application/json", 400}, {"bob", "POST", `{"prompt":"x"}`, "application/json", 403}, {"alice", "GET", "", "", 405}} {
		r := httptest.NewRequest(q.method, "/api/v1/product/stories/ours/mockups/assist", strings.NewReader(q.body))
		r.Header.Set("Content-Type", q.typ)
		if q.who != "" {
			r.Header.Set("Authorization", "Bearer "+f.tokens[q.who])
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		if w.Code != q.status {
			t.Fatalf("%+v got%d %s", q, w.Code, w.Body.String())
		}
	}
	if !Handles("/api/v1/product/stories/ours/mockups/assist") {
		t.Fatal("outerhost route not recognized")
	}
	rows, e := f.repo.ListAttachmentsForStory(ctx, "ours")
	if e != nil || len(rows) != 0 {
		t.Fatal("invalid/denied requests created attachments", rows, e)
	}
}
