package sessionshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/sessionmodel"
	"otto/internal/sessions/names"
	"strings"
)

var relaySchema = httpjson.Schema{Name: "RelayReq", Fields: []httpjson.Field{{Name: "text", Kind: httpjson.String, Required: true}}}
var broadcastSchema = httpjson.Schema{Name: "BroadcastReq", Fields: []httpjson.Field{{Name: "text", Kind: httpjson.String, Required: true}, {Name: "session_ids", Kind: httpjson.Array, Nullable: true, Element: &httpjson.Field{Kind: httpjson.String}}}}

func (h *handler) submitSessionText(ctx context.Context, a auth.Context, s sessionmodel.Session, text string) error {
	if e := AgentMessageRule(ownAgent(a), s); e != nil {
		return e
	}
	if e := h.o.Manager.HumanSubmitTextChecked(ctx, s.ID, a.EffectiveUser.ID, false, text, func(ctx context.Context) error { _, e := h.inputSession(ctx, a, s.ID); return e }); e != nil {
		return e
	}
	if from := ownAgent(a); from != nil {
		h.o.Manager.RecordAgentMessage(ctx, s.ID, *from, text)
	} else {
		h.o.Manager.RecordUserMessage(ctx, s.ID, text)
	}
	return nil
}
func (h *handler) fanout(w http.ResponseWriter, r *http.Request, a auth.Context, workspace, action string) {
	schema := relaySchema
	if action == "broadcast" {
		schema = broadcastSchema
	}
	f, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return
	}
	if e := h.o.Policy.Workspace(r.Context(), a, workspace, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	text := strings.TrimSpace(*httpjson.StringField(f, "text"))
	if text == "" {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: action + " text is empty"})
		return
	}
	candidates, e := h.o.Policy.InputAgents(r.Context(), a, workspace)
	if e != nil {
		problem(w, r, e)
		return
	}
	sent := []string{}
	if action == "broadcast" {
		var ids []string
		_ = json.Unmarshal(f["session_ids"], &ids)
		targets := map[string]bool{}
		for _, id := range ids {
			targets[id] = true
		}
		for _, s := range candidates {
			if (len(targets) == 0 || targets[s.ID]) && h.submitSessionText(r.Context(), a, s, text) == nil {
				sent = append(sent, s.ID)
			}
		}
		write(w, r, 200, struct {
			SessionIDs []string `json:"session_ids"`
		}{sent})
		return
	}
	addresses := make([]names.Addressable, 0, len(candidates))
	for _, s := range candidates {
		var meta map[string]json.RawMessage
		_ = json.Unmarshal(s.Meta, &meta)
		handle, full := s.Title, s.Title
		if raw := meta["name_handle"]; len(raw) > 0 {
			var v *string
			if json.Unmarshal(raw, &v) == nil && v != nil {
				handle = *v
			}
		}
		if raw := meta["name_full"]; len(raw) > 0 {
			var v *string
			if json.Unmarshal(raw, &v) == nil && v != nil {
				full = *v
			}
		}
		addresses = append(addresses, names.Addressable{ID: s.ID, Handle: handle, Full: full, Title: s.Title})
	}
	resolved := names.ResolveAddress(text, addresses)
	for _, id := range resolved.Targets {
		for _, s := range candidates {
			if s.ID == id {
				if h.submitSessionText(r.Context(), a, s, strings.TrimSpace(resolved.Text)) == nil {
					sent = append(sent, id)
				}
				break
			}
		}
	}
	responseText := resolved.Text
	if len(resolved.Targets) == 0 {
		responseText = text
	}
	write(w, r, 200, struct {
		SessionIDs  []string `json:"session_ids"`
		Broadcast   bool     `json:"broadcast"`
		Unaddressed bool     `json:"unaddressed"`
		Text        string   `json:"text"`
	}{sent, resolved.Broadcast, len(resolved.Targets) == 0, responseText})
}
