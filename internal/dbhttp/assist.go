package dbhttp

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/dbviewer"
	"otto/internal/httpjson"
	"otto/internal/identity"
)

var assistSchema = httpjson.Schema{Name: "AssistReq", Fields: []httpjson.Field{
	{Name: "question", Kind: httpjson.String, Required: true}, textField("mode", false), textField("node", false), textField("provider", false), textField("result_context", false), textField("assist_id", false), textField("workspace_id", false), textField("client_request_id", false),
}}
var assistToolSchema = httpjson.Schema{Name: "QueryToolReq", Fields: []httpjson.Field{{Name: "sql", Kind: httpjson.String, Required: true}}}
var explainSchema = httpjson.Schema{Name: "DbExplainReq", Fields: []httpjson.Field{{Name: "content", Kind: httpjson.String, Required: true}, textField("question", false), textField("title", false), textField("workspace_id", false)}}

func (h *handler) assist(w http.ResponseWriter, r *http.Request, route routeSpec, ids map[string]string, user identity.User) {
	var req dbviewer.AssistRequest
	var explain dbviewer.ExplainRequest
	if route.template == "/connections/{id}/db/explain-with-agent" && !decodeRequest(w, r, explainSchema, &explain) {
		return
	}
	if route.template == "/connections/{id}/db/assist" && !decodeRequest(w, r, assistSchema, &req) {
		return
	}
	if h.o.Assistant == nil {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "DB Assistant is not configured on this server"})
		return
	}
	switch route.template {
	case "/connections/{id}/db/explain-with-agent":
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			token, _ = strings.CutPrefix(r.Header.Get("Authorization"), "bearer ")
		}
		result, e := h.o.Assistant.Explain(r.Context(), ids["id"], user, token, explain)
		reply(w, r, result, e)
	case "/connections/{id}/db/assist":
		result, e := h.o.Assistant.Turn(r.Context(), ids["id"], user, req)
		reply(w, r, result, e)
	case "/connections/{id}/db/assist/{aid}/summary":
		result, e := h.o.Assistant.Summary(r.Context(), ids["id"], ids["aid"], user)
		reply(w, r, result, e)
	case "/connections/{id}/db/assist/{aid}":
		e := h.o.Assistant.CloseAssist(r.Context(), ids["id"], ids["aid"], user)
		reply(w, r, map[string]bool{"ok": true}, e)
	}
}

type assistTool struct{ registry *dbviewer.AssistRegistry }

// NewAssistTool is the source PUBLIC assist-key endpoint. Mount it outside
// bearer/session authentication; the owned registry key is its credential.
func NewAssistTool(registry *dbviewer.AssistRegistry) (http.Handler, error) {
	if registry == nil {
		return nil, errors.New("DB assist tool requires owned registry")
	}
	return &assistTool{registry: registry}, nil
}
func (h *assistTool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.EscapedPath(), "/")
	if len(parts) != 6 || parts[1] != "api" || parts[2] != "v1" || parts[3] != "db-assist" || parts[4] == "" || parts[5] != "query" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	id, e := url.PathUnescape(parts[4])
	if e != nil || !utf8.ValidString(id) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `aid`")
		return
	}
	var req struct {
		SQL string `json:"sql"`
	}
	if !decodeRequest(w, r, assistToolSchema, &req) {
		return
	}
	key := r.Header.Get("x-assist-key")
	for _, b := range []byte(key) {
		if b < 32 || b >= 127 {
			key = ""
			break
		}
	}
	result, e := h.registry.QueryTool(r.Context(), id, key, req.SQL)
	reply(w, r, result, e)
}
