package sessionshttp

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
)

var messageSchema = httpjson.Schema{Name: "SessionMessageReq", Fields: []httpjson.Field{{Name: "text", Kind: httpjson.String, Required: true}}}
var openSchema = httpjson.Schema{Name: "OpenAgentSessionReq", Fields: []httpjson.Field{{Name: "provider", Kind: httpjson.String, Required: true}, {Name: "title", Kind: httpjson.String, Nullable: true}, {Name: "cwd", Kind: httpjson.String, Nullable: true}, {Name: "model", Kind: httpjson.String, Nullable: true}, {Name: "prompt", Kind: httpjson.String, Nullable: true}, {Name: "meta", Kind: httpjson.Value, Nullable: true}}}

func (h *handler) inputSession(ctx context.Context, a auth.Context, id string) (sessionmodel.Session, error) {
	s, e := h.o.Manager.Get(ctx, id)
	if e == nil {
		e = h.o.Policy.Input(ctx, a, s)
	}
	return s, e
}
func (h *handler) message(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	f, ok := httpjson.Decode(w, r, messageSchema)
	if !ok {
		return
	}
	text := strings.TrimSpace(*httpjson.StringField(f, "text"))
	if text == "" {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "message text is empty"})
		return
	}
	s, e := h.inputSession(r.Context(), a, id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = AgentMessageRule(ownAgent(a), s); e != nil {
		problem(w, r, e)
		return
	}
	if s.Kind != sessionmodel.Agent {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "messages can only be sent to agent sessions"})
		return
	}
	if s.Status != sessionmodel.Running && s.Status != sessionmodel.Working && s.Status != sessionmodel.Idle {
		problem(w, r, core.Error{Kind: core.Conflict, Detail: "session is " + string(s.Status) + ", not live"})
		return
	}
	var transport struct {
		AgentTransport string `json:"agent_transport"`
	}
	if s.Provider == "codex" && json.Unmarshal(s.Meta, &transport) == nil && transport.AgentTransport == "codex_app_server" {
		// A complete message may use only the already-attached current control.
		// Raw /input keeps its PTY contract and never enters this branch.
		control, err := h.o.Manager.NativeControl(r.Context(), s.ID)
		e = err
		if e == nil {
			var epoch uint64
			epoch, e = parseNativeEpoch(control.Epoch)
			if e == nil {
				_, e = h.o.Manager.HumanStartNativeTurnChecked(r.Context(), s.ID, a.EffectiveUser.ID, false, epoch, text, func(ctx context.Context) error {
					current, err := h.inputSession(ctx, a, s.ID)
					if err != nil {
						return err
					}
					return AgentMessageRule(ownAgent(a), current)
				})
			}
		}
		if e == nil {
			if from := ownAgent(a); from != nil {
				h.o.Manager.RecordAgentMessage(r.Context(), s.ID, *from, text)
			} else {
				h.o.Manager.RecordUserMessage(r.Context(), s.ID, text)
			}
		}
	} else {
		e = h.submitSessionText(r.Context(), a, s, text)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, struct {
		SessionID string `json:"session_id"`
		Delivered bool   `json:"delivered"`
	}{id, true})
}
func nonblank(v *string) *string {
	if v != nil && strings.TrimSpace(*v) == "" {
		return nil
	}
	return v
}
func (h *handler) open(w http.ResponseWriter, r *http.Request, a auth.Context, wsid string) {
	f, ok := httpjson.Decode(w, r, openSchema)
	if !ok {
		return
	}
	if e := h.o.Policy.Workspace(r.Context(), a, wsid, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	provider := strings.TrimSpace(*httpjson.StringField(f, "provider"))
	if provider == "" {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "provider is required"})
		return
	}
	raw := f["meta"]
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(`{}`)
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "meta must be an object"})
		return
	}
	if _, ok := m["work"]; !ok {
		m["work"] = json.RawMessage(`{"origin":"delegation"}`)
	}
	if own := ownAgent(a); own != nil {
		m["delegated_by"], _ = json.Marshal(*own)
	} else {
		delete(m, "delegated_by")
	}
	raw, _ = json.Marshal(m)
	req := sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: nonblank(httpjson.StringField(f, "title")), CWD: nonblank(httpjson.StringField(f, "cwd")), Model: httpjson.StringField(f, "model"), Meta: raw}
	ws, e := h.o.Workspaces.Get(r.Context(), wsid)
	if e != nil {
		problem(w, r, e)
		return
	}
	if lead := ownAgent(a); lead != nil {
		if e = h.o.Manager.CheckAgentCWD(r.Context(), ws, *lead, req.CWD); e != nil {
			problem(w, r, e)
			return
		}
	}
	s, e := h.o.Manager.Create(r.Context(), ws, a.EffectiveUser.ID, req, nil)
	if e != nil {
		problem(w, r, e)
		return
	}
	prompt := ""
	if p := httpjson.StringField(f, "prompt"); p != nil {
		prompt = strings.TrimSpace(*p)
	}
	dispatch := "none"
	if prompt != "" {
		dispatch = "queued"
		sid := s.ID
		go func() {
			if h.o.Manager.SubmitPrompt(h.o.Shutdown, sid, prompt) {
				h.o.Manager.RecordUserMessage(h.o.Shutdown, sid, prompt)
			} else {
				slog.Warn("delegation: session ended before its opening prompt was sent", "session", sid)
			}
		}()
	}
	write(w, r, 200, struct {
		Session        sessionmodel.Session `json:"session"`
		PromptDispatch string               `json:"prompt_dispatch"`
	}{s, dispatch})
}
