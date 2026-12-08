package channelshttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"strings"
	"testing"
)

func TestRetainedPublicWebhookUsesPlainSerdeJSONError(t *testing.T) {
	_, s, ss := channelHTTPFixture(t)
	if e := channelsrepo.NewIntegrationsRepo(s).Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Webhook, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	if e := ss.Put("chan-bot-w-webhook", "private-key"); e != nil {
		t.Fatal(e)
	}
	p, e := NewPublic(PublicOptions{Lifecycle: context.Background(), Store: s, Secrets: ss, Transports: channels.NewTransports(channels.TransportOptions{})})
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	r := httptest.NewRequest("POST", "/api/v1/webhooks/w", strings.NewReader(`{"text":5}`))
	r.Header.Set("X-Otto-Webhook-Key", "private-key")
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	var problem struct{ Code, Message string }
	e = json.Unmarshal(w.Body.Bytes(), &problem)
	want := "invalid JSON body: invalid type: integer `5`, expected a string at line 1 column 9"
	if w.Code != 400 || e != nil || problem.Code != "invalid" || problem.Message != want {
		t.Fatalf("plain serde response=%d %s decode=%v", w.Code, w.Body.String(), e)
	}
}
