package sessionshttp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
)

func nativeControlAction(action string) bool { return strings.HasPrefix(action, "native-") }
func nativeShareAllowed(a auth.Context, rt route, method string) bool {
	s := a.Scope
	if s == nil {
		return true
	}
	if s.OTPPending || s.SessionID != rt.id {
		return false
	}
	if method == http.MethodGet && rt.action == "native-control" {
		return true
	}
	return method == http.MethodPost && s.Role == auth.Editor && (rt.action == "native-turn" || rt.action == "native-interrupt")
}
func sameNativeScope(a, b *auth.SessionScope) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.SessionID == b.SessionID && a.Role == b.Role && a.OTPPending == b.OTPPending
}
func sameNativeID(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// Re-resolve the actual request credential and current input policy both at
// entry and on the sole native writer after dequeue. A transport does not
// introduce a blanket human-only input restriction. Scoped/agent actors retain
// the exact old input/lifecycle arms and native room authority.
func (h *handler) nativeReauthorize(r *http.Request, original auth.Context, rt route) func(context.Context) error {
	return func(ctx context.Context) error {
		request := r.Clone(ctx)
		a, e := h.o.Resolve(request)
		if e != nil {
			return e
		}
		if a.EffectiveUser.ID == "" {
			return core.Error{Kind: core.Unauthorized}
		}
		if a.EffectiveUser.ID != original.EffectiveUser.ID || a.RealUser.ID != original.RealUser.ID || a.MCPOnly != original.MCPOnly || !sameNativeScope(a.Scope, original.Scope) || !sameNativeID(ownAgent(a), ownAgent(original)) {
			return forbidden("session input credential changed")
		}
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		ctx = auth.WithRequestCredential(ctx, auth.RequestCredential{Agent: !human(a), RootWithheld: !human(a)})
		request = request.WithContext(ctx)
		if a.Scope != nil {
			if !nativeShareAllowed(a, rt, r.Method) {
				return forbidden("share token is scoped to a single session")
			}
		} else if e = h.o.Policy.Authorize(request, a, rt.pattern); e != nil {
			return e
		}
		s, e := h.o.Manager.Get(ctx, rt.id)
		if e != nil {
			return e
		}
		// Keep the original scoped identity's root withholding for the source
		// workspace/session checks before Input reloads its durable user row.
		if e = h.o.Policy.Workspace(ctx, a, s.WorkspaceID, auth.Editor); e != nil {
			return e
		}
		if e = h.o.Policy.Session(ctx, a, s); e != nil {
			return e
		}
		if e = h.o.Policy.Input(ctx, a, s); e != nil {
			return e
		}
		return AgentInputRule(ownAgent(a), s, rt.action == "native-attach" || rt.action == "native-resume")
	}
}

// This new typed surface is intentionally strict. Existing Serde-compatible
// JSON routes keep their original unknown-field behavior.
func nativeBody(r *http.Request, action string) (map[string]string, error) {
	media, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || !(media == "application/json" || strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "+json")) {
		return nil, core.Error{Kind: core.UnsupportedMedia, Detail: "native control requires application/json"}
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, 2*1024*1024+1))
	if e != nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "could not read native control body"}
	}
	if len(raw) > 2*1024*1024 {
		return nil, core.Error{Kind: core.PayloadTooLarge, Detail: "native control body exceeds limit"}
	}
	if !utf8.Valid(raw) {
		return nil, core.Error{Kind: core.Invalid, Detail: "native control body must be UTF-8"}
	}
	allowed := map[string]bool{"epoch": true}
	if action == "native-turn" {
		allowed["text"] = true
		allowed["mode"] = true
	}
	if action == "native-interrupt" {
		allowed["expected_turn_id"] = true
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	token, e := d.Token()
	if e != nil || token != json.Delim('{') {
		return nil, core.Error{Kind: core.Invalid, Detail: "native control body must be an object"}
	}
	fields := map[string]string{}
	for d.More() {
		key, e := d.Token()
		if e != nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "invalid native control JSON"}
		}
		name, ok := key.(string)
		if !ok || !allowed[name] {
			return nil, core.Error{Kind: core.Invalid, Detail: "unknown native control field"}
		}
		if _, seen := fields[name]; seen {
			return nil, core.Error{Kind: core.Invalid, Detail: "duplicate native control field"}
		}
		var value string
		if e = d.Decode(&value); e != nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "native control fields must be strings"}
		}
		fields[name] = value
	}
	if _, e = d.Token(); e != nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "invalid native control JSON"}
	}
	var trailing any
	if e = d.Decode(&trailing); e != io.EOF {
		return nil, core.Error{Kind: core.Invalid, Detail: "native control body has trailing JSON"}
	}
	for key := range allowed {
		if key == "mode" {
			continue // Optional: absence preserves the original default turn.
		}
		if _, ok := fields[key]; !ok {
			return nil, core.Error{Kind: core.Invalid, Detail: "missing native control field " + key}
		}
	}
	if action == "native-turn" {
		mode, present := fields["mode"]
		if present && mode != "default" && mode != "plan" {
			return nil, core.Error{Kind: core.Invalid, Detail: "native turn mode must be default or plan"}
		}
	}
	if action == "native-turn" && (strings.TrimSpace(fields["text"]) == "" || len(fields["text"]) > 131072) {
		return nil, core.Error{Kind: core.Invalid, Detail: "native turn text must contain 1 to 131072 UTF-8 bytes"}
	}
	if action == "native-interrupt" && strings.TrimSpace(fields["expected_turn_id"]) == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: "native interrupt requires the captured turn"}
	}
	return fields, nil
}
func parseNativeEpoch(value string) (uint64, error) {
	if value == "" {
		return 0, core.Error{Kind: core.Invalid, Detail: "native epoch must be a decimal string"}
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return 0, core.Error{Kind: core.Invalid, Detail: "native epoch must be a decimal string"}
		}
	}
	v, e := strconv.ParseUint(value, 10, 64)
	if e != nil {
		return 0, core.Error{Kind: core.Invalid, Detail: "native epoch exceeds uint64"}
	}
	return v, nil
}
func (h *handler) nativeControl(w http.ResponseWriter, r *http.Request, a auth.Context, rt route) {
	if rt.action == "native-requests" || rt.action == "native-answer" {
		h.nativeQuestions(w, r, a, rt)
		return
	}
	if rt.action == "native-control" {
		s, e := h.o.Manager.Get(r.Context(), rt.id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if e = h.o.Policy.Session(r.Context(), a, s); e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.o.Manager.NativeControl(r.Context(), rt.id)
		respond(w, r, v, e)
		return
	}
	check := h.nativeReauthorize(r, a, rt)
	if e := check(r.Context()); e != nil {
		problem(w, r, e)
		return
	}
	fields, e := nativeBody(r, rt.action)
	if e != nil {
		problem(w, r, e)
		return
	}
	epoch, e := parseNativeEpoch(fields["epoch"])
	if e != nil {
		problem(w, r, e)
		return
	}
	switch rt.action {
	case "native-attach":
		_, e = h.o.Manager.HumanAttachNativeThreadChecked(r.Context(), rt.id, a.EffectiveUser.ID, a.Scope != nil, epoch, check)
		if e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.o.Manager.NativeControl(r.Context(), rt.id)
		respond(w, r, v, e)
	case "native-resume":
		previous, e := h.o.Manager.NativeControl(r.Context(), rt.id)
		if e != nil {
			problem(w, r, e)
			return
		}
		_, e = h.o.Manager.HumanResumeNativeThreadChecked(r.Context(), rt.id, a.EffectiveUser.ID, a.Scope != nil, epoch, check)
		if e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.o.Manager.NativeControl(r.Context(), rt.id)
		if e != nil {
			problem(w, r, e)
			return
		}
		nextEpoch, e := strconv.ParseUint(v.Epoch, 10, 64)
		if e != nil || nextEpoch <= epoch || previous.ThreadID == nil || v.ThreadID == nil || *previous.ThreadID != *v.ThreadID {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "native resume acknowledgment changed; refresh the retained thread before acting again"})
			return
		}
		respond(w, r, v, nil)
	case "native-turn":
		mode := fields["mode"]
		if mode == "" {
			mode = "default"
		}
		turn, e := h.o.Manager.HumanStartNativeTurnWithModeChecked(r.Context(), rt.id, a.EffectiveUser.ID, a.Scope != nil, epoch, fields["text"], mode, check)
		if e != nil {
			problem(w, r, e)
			return
		}
		v, e := h.o.Manager.NativeControl(r.Context(), rt.id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if v.Epoch != strconv.FormatUint(epoch, 10) || v.ThreadID == nil {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "native turn acknowledged but control changed; refresh before sending again"})
			return
		}
		write(w, r, 200, struct {
			Accepted bool   `json:"accepted"`
			Epoch    string `json:"epoch"`
			ThreadID string `json:"thread_id"`
			TurnID   string `json:"turn_id"`
			Revision string `json:"revision"`
		}{true, v.Epoch, *v.ThreadID, turn, v.Revision})
	case "native-interrupt":
		e = h.o.Manager.HumanInterruptNativeTurnChecked(r.Context(), rt.id, a.EffectiveUser.ID, a.Scope != nil, epoch, fields["expected_turn_id"], check)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, struct {
			Requested bool `json:"requested"`
		}{true})
	default:
		problem(w, r, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unsupported native control action %q", rt.action)})
	}
}
