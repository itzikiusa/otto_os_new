package channelshttp

import (
	"context"
	"net/http"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"testing"
)

func TestWebhookSharedGuardActualEnabledKeyAndHeaderPrecedence(t *testing.T) {
	_, s, ss := channelHTTPFixture(t)
	ctx := context.Background()
	hdr := http.Header{"X-Otto-Webhook-Key": []string{"fixture"}}
	if _, e := WebhookKeyGuard(ctx, s, ss, "w", hdr); e == nil || e.Status != 404 {
		t.Fatal(e)
	}
	repo := channelsrepo.NewIntegrationsRepo(s)
	if e := repo.Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Webhook, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	if _, e := WebhookKeyGuard(ctx, s, ss, "w", hdr); e == nil || e.Status != 401 || e.Message != "webhook key not configured" {
		t.Fatal(e)
	}
	if e := ss.Put("chan-bot-w-webhook", "fixture"); e != nil {
		t.Fatal(e)
	}
	if _, e := WebhookKeyGuard(ctx, s, ss, "w", hdr); e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct {
		custom, authorization string
		ok                    bool
	}{{"wrong", "Bearer fixture", false}, {" ", "Bearer fixture", true}, {"", "bearer fixture", true}, {"", "BEARER fixture", false}, {"fixture", "Bearer wrong", true}, {"fixture\u00a0", "Bearer wrong", false}} {
		h := http.Header{}
		h.Set("X-Otto-Webhook-Key", v.custom)
		h.Set("Authorization", v.authorization)
		_, e := WebhookKeyGuard(ctx, s, ss, "w", h)
		if (e == nil) != v.ok {
			t.Fatal(v, e)
		}
	}
	if e := repo.Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Webhook, Enabled: false}); e != nil {
		t.Fatal(e)
	}
	if _, e := WebhookKeyGuard(ctx, s, ss, "w", hdr); e == nil || e.Status != 404 {
		t.Fatal("disabled key still works", e)
	}
}
