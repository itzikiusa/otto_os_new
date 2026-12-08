package channelshttp

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"io"
	"net/http"
	"net/url"
	"otto/internal/channels"
	"otto/internal/httpjson"
	"otto/internal/secrets"
	"otto/internal/serdejson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strings"
	"unicode/utf8"
)

type PublicOptions struct {
	Lifecycle  context.Context
	Store      *state.Store
	Secrets    secrets.SecretStore
	Bridge     *channels.Bridge
	Transports *channels.Transports
}
type PublicHandler struct {
	o PublicOptions
	*requestLifetime
}

func NewPublic(o PublicOptions) (*PublicHandler, error) {
	if o.Lifecycle == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || nilDependency(o.Secrets) || !o.Transports.Ready() {
		return nil, errors.New("public channels require lifecycle, actual state, shared secrets and transports")
	}
	if e := o.Lifecycle.Err(); e != nil {
		return nil, e
	}
	return &PublicHandler{o: o, requestLifetime: newRequestLifetime(o.Lifecycle)}, nil
}
func (p *PublicHandler) UsesStore(s *state.Store) bool { return p.o.Store == s }
func publicWorkspace(r *http.Request) (string, bool) {
	parts := strings.Split(r.URL.EscapedPath(), "/")
	if len(parts) != 5 || parts[1] != "api" || parts[2] != "v1" || parts[3] != "webhooks" || parts[4] == "" {
		return "", false
	}
	ws, e := url.PathUnescape(parts[4])
	return ws, e == nil
}
func (p *PublicHandler) Handles(r *http.Request) bool { _, ok := publicWorkspace(r); return ok }

var inboundSchema = serdejson.Schema{Name: "InboundReq", Fields: []serdejson.Field{{Name: "text", Kind: serdejson.String, Required: true}, {Name: "conversation", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "thread", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "user", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "callback_url", Kind: serdejson.String, Nullable: true, Default: true}}}

func (p *PublicHandler) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	workspace, ok := publicWorkspace(request)
	if !ok {
		http.NotFound(w, request)
		return
	}
	telemetryrequest.SelectedRoute(request, "/api/v1/webhooks/{workspace_id}")
	if request.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	r, done, ok := p.begin(w, request)
	if !ok {
		return
	}
	defer done()
	if !utf8.ValidString(workspace) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `workspace_id`")
		return
	}
	// Axum Bytes extraction runs before the handler's credential gate, with no
	// JSON media check. JSON syntax is interpreted only after the key is valid.
	raw, e := io.ReadAll(io.LimitReader(r.Body, httpjson.DefaultBodyLimit+1))
	if e != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+e.Error())
		return
	}
	if len(raw) > httpjson.DefaultBodyLimit {
		httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return
	}
	i, failure := WebhookKeyGuard(r.Context(), p.o.Store, p.o.Secrets, workspace, r.Header)
	if failure != nil {
		failure.Write(w, r)
		return
	}
	fields, decode := serdejson.Parse(raw, inboundSchema)
	if decode != nil {
		(&WebhookProblem{400, "invalid", "invalid JSON body: " + decode.Plain()}).Write(w, r)
		return
	}
	text := strings.TrimSpace(*httpjson.StringField(fields, "text"))
	if text == "" {
		(&WebhookProblem{400, "invalid", "`text` must not be empty"}).Write(w, r)
		return
	}
	if p.o.Bridge == nil {
		(&WebhookProblem{503, "unavailable", "no root user yet — finish onboarding first"}).Write(w, r)
		return
	}
	nonblank := func(key string) *string {
		s := httpjson.StringField(fields, key)
		if s == nil || strings.TrimSpace(*s) == "" {
			return nil
		}
		return s
	}
	user := nonblank("user")
	conversation := nonblank("conversation")
	if conversation == nil {
		conversation = user
	}
	if conversation == nil {
		s := "wh-" + uuid.NewString()
		conversation = &s
	}
	callback := nonblank("callback_url")
	if callback == nil {
		if s := strings.TrimSpace(i.ChannelID); s != "" {
			callback = &s
		}
	}
	sender := "webhook"
	if user != nil {
		sender = *user
	}
	msg := channels.Inbound{WorkspaceID: workspace, Chat: *conversation, Thread: nonblank("thread"), User: sender, Text: text}
	admission := p.o.Bridge.Admission().Admit("webhook:"+workspace, msg.Chat, msg.Thread)
	if admission.Kind != channels.AdmissionWork {
		admission.Close()
		(&WebhookProblem{429, "busy", "Inbound message queue is full; retry later"}).Write(w, r)
		return
	}
	if !p.o.Bridge.Submit(i, p.o.Transports.Webhook(callback), msg, admission.Work) {
		admission.Close()
		(&WebhookProblem{503, "unavailable", "Channels runtime is closed"}).Write(w, r)
		return
	}
	write(w, r, 202, struct {
		Accepted     bool   `json:"accepted"`
		Conversation string `json:"conversation"`
	}{true, *conversation})
}
