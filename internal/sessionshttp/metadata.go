package sessionshttp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"otto/internal/sessionmodel"
)

// AgentInputRule is the source raw-input/lifecycle confinement. Message routes
// add the narrower agent-to-agent exception through AgentMessageRule.
func AgentInputRule(own *string, target sessionmodel.Session, allowDelegated bool) error {
	if own == nil || *own == target.ID {
		return nil
	}
	var meta map[string]json.RawMessage
	_ = json.Unmarshal(target.Meta, &meta)
	var delegated *string
	_ = json.Unmarshal(meta["delegated_by"], &delegated)
	if allowDelegated && delegated != nil && *delegated == *own {
		return nil
	}
	return forbidden("an agent session's credential may only act on its own session or a worker it opened")
}
func AgentMessageRule(own *string, target sessionmodel.Session) error {
	if own != nil && target.Kind == sessionmodel.Agent && target.Provider != "shell" {
		return nil
	}
	return AgentInputRule(own, target, true)
}

var bindingKeys = []string{"k8s", "aws", "connection_id", "source", "resource_node", "swarm_id", "agent_id", "project_id", "task_id", "run_id", "swarm_run_id"}
var serverKeys = []string{"ui_control", "client_id", "delegated_by", "nested_provider", "nested_cwd", "nested_pid", "read_only", "project_settings", "allow_subagents", "personal_agent", "account_id", "agent_transport"}

const serverOwnedError = "ui_control / client_id / delegated_by / nested_* and the confinement keys (read_only, project_settings, allow_subagents, personal_agent, account_id, agent_transport) are server-owned (ui_control: use POST /sessions/{id}/ui-control)"

func sameValue(a, b json.RawMessage) bool {
	var x, y any
	da, db := json.NewDecoder(bytes.NewReader(a)), json.NewDecoder(bytes.NewReader(b))
	da.UseNumber()
	db.UseNumber()
	if da.Decode(&x) != nil || db.Decode(&y) != nil {
		return len(a) == 0 && len(b) == 0
	}
	x, ex := normalizeNumbers(x)
	y, ey := normalizeNumbers(y)
	return ex == nil && ey == nil && reflect.DeepEqual(x, y)
}

// Serde Value keeps integer and float Number variants distinct. Its float
// equality equates the two signed zeros; lexeme spelling is not identity.
func normalizeNumbers(v any) (any, error) {
	switch x := v.(type) {
	case json.Number:
		n, e := serdejson.NormalizeNumber(string(x))
		if e != nil {
			return nil, e
		}
		if n == "-0.0" {
			n = "0.0"
		}
		return n, nil
	case []any:
		for i, item := range x {
			v, e := normalizeNumbers(item)
			if e != nil {
				return nil, e
			}
			x[i] = v
		}
		return x, nil
	case map[string]any:
		for k, item := range x {
			v, e := normalizeNumbers(item)
			if e != nil {
				return nil, e
			}
			x[k] = v
		}
		return x, nil
	default:
		return v, nil
	}
}
func protectedPatch(a auth.Context, stored, patch json.RawMessage) (json.RawMessage, error) {
	var before, after map[string]json.RawMessage
	_ = json.Unmarshal(stored, &before)
	if json.Unmarshal(patch, &after) != nil || after == nil {
		return patch, nil
	}
	for _, key := range bindingKeys {
		if raw, ok := after[key]; ok && !sameValue(raw, before[key]) {
			return nil, forbidden("resource session bindings cannot be edited")
		}
	}
	if raw, ok := after["mcp_profiles"]; ok && !sameValue(raw, before["mcp_profiles"]) {
		if ownAgent(a) != nil {
			return nil, forbidden("an agent session cannot change its own MCP profile — a person picks it in Otto")
		}
		valid := string(raw) == "null"
		if !valid {
			var ids []json.RawMessage
			if json.Unmarshal(raw, &ids) == nil && ids != nil && len(ids) <= 16 {
				valid = true
				for _, id := range ids {
					var s *string
					if json.Unmarshal(id, &s) != nil || s == nil || strings.TrimSpace(*s) == "" || strings.Contains(*s, ",") {
						valid = false
						break
					}
				}
			}
		}
		if !valid {
			return nil, core.Error{Kind: core.Invalid, Detail: "mcp_profiles must be null or a list of up to 16 profile ids"}
		}
	}
	for _, key := range serverKeys {
		if raw, ok := after[key]; ok && !sameValue(raw, before[key]) {
			return nil, forbidden(serverOwnedError)
		}
	}
	for _, key := range bindingKeys {
		delete(after, key)
	}
	for _, key := range serverKeys {
		delete(after, key)
	}
	raw, _ := json.Marshal(after)
	return raw, nil
}
func (h *handler) patch(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	f, ok := httpjson.Decode(w, r, updateSchema)
	if !ok {
		return
	}
	s, e := h.o.Manager.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = h.o.Policy.Session(r.Context(), a, s); e != nil {
		problem(w, r, e)
		return
	}
	if e = AgentInputRule(ownAgent(a), s, true); e != nil {
		problem(w, r, e)
		return
	}
	patch := f["meta"]
	if string(patch) == "null" {
		patch = nil
	}
	if len(patch) > 0 {
		patch, e = protectedPatch(a, s.Meta, patch)
		if e != nil {
			problem(w, r, e)
			return
		}
	}
	// Title is persisted first. Metadata failure deliberately retains that write.
	if title := httpjson.StringField(f, "title"); title != nil {
		s, e = h.o.Manager.UpdateTitle(r.Context(), id, *title)
		if e != nil {
			problem(w, r, e)
			return
		}
	}
	if len(patch) > 0 {
		s, e = h.o.Manager.UpdateMeta(r.Context(), id, patch)
	}
	respond(w, r, s, e)
}

var bulkSchema = httpjson.Schema{Name: "BulkSessionsReq", Fields: []httpjson.Field{{Name: "action", Kind: httpjson.String, Required: true}, {Name: "ids", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.String}}}}

type bulkResult struct {
	ID    string  `json:"id"`
	OK    bool    `json:"ok"`
	Error *string `json:"error,omitempty"`
}

func (h *handler) bulk(w http.ResponseWriter, r *http.Request, a auth.Context) {
	f, ok := httpjson.Decode(w, r, bulkSchema)
	if !ok {
		return
	}
	action := *httpjson.StringField(f, "action")
	if action != "archive" && action != "delete" && action != "kill" {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "action must be one of: archive, delete, kill"})
		return
	}
	var ids []string
	_ = json.Unmarshal(f["ids"], &ids)
	if len(ids) > 200 {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "at most 200 ids per bulk request"})
		return
	}
	out := make([]bulkResult, 0, len(ids))
	for _, id := range ids {
		s, e := h.o.Manager.Get(r.Context(), id)
		if e == nil {
			e = h.o.Policy.Session(r.Context(), a, s)
		}
		if e == nil {
			e = AgentInputRule(ownAgent(a), s, true)
		}
		if e == nil {
			switch action {
			case "archive":
				_, e = h.o.Manager.Archive(r.Context(), id)
			case "delete":
				e = h.o.Manager.Remove(r.Context(), id)
			case "kill":
				e = h.o.Manager.KillSession(r.Context(), id)
			}
		}
		v := bulkResult{ID: id, OK: e == nil}
		if e != nil {
			message := e.Error()
			if message == "forbidden: not the session owner or a workspace admin" {
				message = "forbidden: forbidden"
			}
			v.Error = &message
		}
		out = append(out, v)
	}
	write(w, r, 200, out)
}
