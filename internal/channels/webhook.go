package channels

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"otto/internal/channelmodel"
	"otto/internal/netguard"
	"strings"
	"sync"
	"time"
)

var webhookClient struct {
	once   sync.Once
	client *http.Client
}

type WebhookAdapter struct {
	callback *string
	guard    *netguard.Guard
	http     *http.Client
}

func NewWebhookAdapter(callback *string) *WebhookAdapter { return newWebhookAdapter(callback, nil) }
func newWebhookAdapter(callback *string, guard *netguard.Guard) *WebhookAdapter {
	var own *string
	if callback != nil && strings.TrimSpace(*callback) != "" {
		v := *callback
		own = &v
	}
	a := &WebhookAdapter{callback: own, guard: guard}
	if guard != nil {
		a.http = guard.NewClient()
		a.http.Timeout = 20 * time.Second
	} else {
		webhookClient.once.Do(func() { webhookClient.client = netguard.NewClient(); webhookClient.client.Timeout = 20 * time.Second })
		a.http = webhookClient.client
	}
	return a
}
func (a *WebhookAdapter) post(ctx context.Context, payload any) error {
	if a.callback == nil {
		return nil
	}
	e := a.guard.CheckURL(ctx, *a.callback)
	if e != nil {
		return fmt.Errorf("webhook callback blocked: %w", e)
	}
	canonical, e := netguard.ParseURL(*a.callback)
	if e != nil {
		return e
	}
	resp, e := postJSON(ctx, a.http, canonical.String(), payload, nil)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	return statusError(resp)
}

// Source webhook activity-feed send/edit/typing are suppressed: only replies,
// notices and files are callbacks, including the source no-callback opt-out.
func (a *WebhookAdapter) Send(context.Context, string, *string, string) (string, error) {
	return "", nil
}
func (a *WebhookAdapter) Edit(context.Context, string, string, string) error { return nil }
func (a *WebhookAdapter) Typing(context.Context, string) error               { return nil }
func (a *WebhookAdapter) SupportsTyping() bool                               { return false }
func (a *WebhookAdapter) Channel() channelmodel.Channel                      { return channelmodel.Webhook }
func (a *WebhookAdapter) SendFormatted(ctx context.Context, chat string, thread *string, text string) (string, error) {
	return "", a.post(ctx, struct {
		Kind         string  `json:"kind"`
		Conversation string  `json:"conversation"`
		Thread       *string `json:"thread"`
		Text         string  `json:"text"`
	}{"reply", chat, thread, text})
}
func (a *WebhookAdapter) SendNotice(ctx context.Context, chat string, thread *string, text string) (string, error) {
	return "", a.post(ctx, struct {
		Kind         string  `json:"kind"`
		Conversation string  `json:"conversation"`
		Thread       *string `json:"thread"`
		Text         string  `json:"text"`
	}{"error", chat, thread, text})
}
func (a *WebhookAdapter) Upload(ctx context.Context, chat string, thread *string, filename string, content []byte) error {
	return a.post(ctx, struct {
		Kind          string  `json:"kind"`
		Conversation  string  `json:"conversation"`
		Thread        *string `json:"thread"`
		Filename      string  `json:"filename"`
		ContentBase64 string  `json:"content_base64"`
	}{"file", chat, thread, filename, base64.StdEncoding.EncodeToString(content)})
}

var _ Adapter = (*WebhookAdapter)(nil)
