package channelshttp

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/secrets"
	"otto/internal/state"
	"strings"
)

// WebhookProblem preserves the public source gate's explicit status/message;
// unlike a normal domain error its message has no added kind prefix.
type WebhookProblem struct {
	Status        int
	Code, Message string
}

func (e *WebhookProblem) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }
func (e *WebhookProblem) Write(w http.ResponseWriter, r *http.Request) {
	write(w, r, e.Status, struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{e.Code, e.Message})
}
func headerASCII(s string) bool {
	for i := range len(s) {
		if s[i] != '\t' && (s[i] < 32 || s[i] >= 127) {
			return false
		}
	}
	return true
}
func extractWebhookKey(headers http.Header) string {
	if v := headers.Get("X-Otto-Webhook-Key"); headerASCII(v) {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	v := headers.Get("Authorization")
	if !headerASCII(v) {
		return ""
	}
	if s, ok := strings.CutPrefix(v, "Bearer "); ok {
		return strings.TrimSpace(s)
	}
	if s, ok := strings.CutPrefix(v, "bearer "); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

// WebhookKeyGuard is the one actual credential gate shared by public channel,
// Run with Otto and swarm callers. It never authenticates an Otto bearer token.
func WebhookKeyGuard(ctx context.Context, store *state.Store, ss secrets.SecretStore, workspace string, headers http.Header) (channelmodel.Integration, *WebhookProblem) {
	var zero channelmodel.Integration
	i, e := channelsrepo.NewIntegrationsRepo(store).Get(ctx, workspace, channelmodel.Webhook)
	if e != nil {
		return zero, &WebhookProblem{500, "internal", e.Error()}
	}
	if i == nil || !i.Enabled {
		return zero, &WebhookProblem{404, "not_found", "no enabled webhook for this workspace"}
	}
	expected, ok, e := ss.Get("chan-bot-" + workspace + "-webhook")
	if e != nil || !ok || expected == "" {
		return zero, &WebhookProblem{401, "unauthorized", "webhook key not configured"}
	}
	presented := extractWebhookKey(headers)
	if presented == "" || subtle.ConstantTimeCompare([]byte(presented), []byte(expected)) != 1 {
		return zero, &WebhookProblem{401, "unauthorized", "invalid or missing webhook key"}
	}
	return *i, nil
}
