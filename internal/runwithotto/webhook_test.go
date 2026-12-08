package runwithotto

import (
	"context"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/secrets"
	"strings"
	"testing"
)

func TestSourceRunWebhookEnabledKeyRawBodyAndOnboardingOrder(t *testing.T) {
	r, _, _ := controlFixture(t)
	secret := secrets.NewFileStore(t.TempDir())
	h, e := NewRunWebhook(RunWebhookOptions{Runtime: r, Secrets: secret})
	if e != nil {
		t.Fatal(e)
	}
	call := func(path, body, key string) *httptest.ResponseRecorder {
		q := httptest.NewRequest("POST", path, strings.NewReader(body))
		q.Header.Set("X-Otto-Webhook-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, q)
		return w
	}
	w := call("/api/v1/webhooks/ws/run", "{", "wrong")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = channelsrepo.NewIntegrationsRepo(r.o.Service.o.Store).Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "ws", Channel: channelmodel.Webhook, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	w = call("/api/v1/webhooks/ws/run", "{", "wrong")
	if w.Code != 401 || !strings.Contains(w.Body.String(), "webhook key not configured") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = secret.Put("chan-bot-ws-webhook", "owned-key"); e != nil {
		t.Fatal(e)
	}
	w = call("/api/v1/webhooks/ws/run", "{", "wrong")
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("/api/v1/webhooks/ws/run", "{", "owned-key")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid JSON body:") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("/api/v1/webhooks/ws/run", `{"source_kind":"channel","seed_text":"owned"}`, "owned-key")
	if w.Code != 503 || !strings.Contains(w.Body.String(), "finish onboarding first") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("/api/v1/webhooks/ws/run", strings.Repeat("x", 2*1024*1024+1), "wrong")
	if w.Code != 413 {
		t.Fatal("raw Bytes cap must precede key gate", w.Code, w.Body.String())
	}
	w = call("/api/v1/webhooks/%FF/run", "{", "wrong")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Invalid UTF-8") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceWebhookRunMayOnlyNameItsOwnWorkspaceRepo(t *testing.T) {
	r, _, _ := controlFixture(t)
	ctx := context.Background()
	if _, e := r.o.Service.o.Store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('other','other','/owned','2026-10-01T00:00:00Z');INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('repo','other','private','/owned','2026-10-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	for _, q := range []struct {
		ws   string
		id   *string
		want bool
	}{{"other", webhookString("repo"), true}, {"ws", nil, true}, {"ws", webhookString(" "), true}, {"ws", webhookString("repo"), false}, {"ws", webhookString("no-such-repo"), false}} {
		if got := r.webhookRepoInWorkspace(ctx, q.ws, q.id); got != q.want {
			t.Fatal(q, got)
		}
	}
}

func webhookString(v string) *string { return &v }
