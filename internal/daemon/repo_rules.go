package daemon

import (
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/orderedjson"
	"otto/internal/reporules"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"unicode/utf8"
)

var repoRulesRoutes = []authRoute{
	{"/api/v1/workspaces/:id/repo-rules", []string{"GET", "HEAD"}},
	{"/api/v1/repo-rules/:id/toggle", []string{"POST"}},
	{"/api/v1/repo-rules/:id", []string{"DELETE"}},
}

// Repo rules start no detached work. dispatchManualHTTP admits these requests
// through the shared borrowedHTTP lifetime before workspace/state retirement.
func mountRepoRules(store *state.Store, policy authRoutePolicy, mount func([]authRoute, http.Handler), resolve func(*http.Request) (auth.Context, error)) {
	rules, workspaces, roles := reporules.New(store), workspaces.New(store), access.NewRoleChecker(store)
	mount(repoRulesRoutes, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, e := resolve(r)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
		human := caller.IsHuman(a)
		r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		if e = policy.managedWrite(r, a); e != nil {
			WriteProblem(w, e)
			return
		}
		need := access.Edit
		if r.Method == "GET" {
			need = access.View
		}
		if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Context, need, "requires context:"+need.String()); e != nil {
			WriteProblem(w, e)
			return
		}
		parts := strings.Split(r.URL.EscapedPath(), "/")
		list := len(parts) == 6 && parts[3] == "workspaces"
		raw, key := parts[4], "id"
		if list {
			key = "ws"
		}
		id, e := url.PathUnescape(raw)
		if e != nil || !utf8.ValidString(id) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
			return
		}
		var enabled bool
		if r.Method == "POST" {
			fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "ToggleReq", Fields: []httpjson.Field{{Name: "enabled", Kind: httpjson.Bool, Required: true}}})
			if !ok {
				return
			}
			enabled = *httpjson.BoolField(fields, "enabled")
		}
		if list {
			if e = roles.Check(r.Context(), a.EffectiveUser, id, auth.Viewer); e != nil {
				WriteProblem(w, e)
				return
			}
			values, e := rules.List(r.Context(), id)
			if e != nil {
				WriteProblem(w, e)
				return
			}
			writeRepoRuleJSON(w, r, values)
			return
		}
		existing, e := rules.Get(r.Context(), id)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		if e = roles.Check(r.Context(), a.EffectiveUser, existing.WorkspaceID, auth.Editor); e != nil {
			WriteProblem(w, e)
			return
		}
		if r.Method == "POST" {
			value, e := rules.SetEnabled(r.Context(), id, enabled)
			if e != nil {
				WriteProblem(w, e)
				return
			}
			_ = rules.ApplyToContext(r.Context(), workspaces, value.WorkspaceID)
			writeRepoRuleJSON(w, r, value)
			return
		}
		if r.Method != "DELETE" {
			WriteProblem(w, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
			return
		}
		if e = rules.Delete(r.Context(), id); e != nil {
			WriteProblem(w, e)
			return
		}
		_ = rules.ApplyToContext(r.Context(), workspaces, existing.WorkspaceID)
		w.WriteHeader(http.StatusNoContent)
	}))
}

func writeRepoRuleJSON(w http.ResponseWriter, r *http.Request, value any) {
	b, err := orderedjson.Marshal(value)
	if err != nil {
		WriteProblem(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}
