package skillshttp

import (
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// HTTPBinding records an explicit source method. GET also serves source HEAD.
type HTTPBinding struct{ Method, Pattern string }

var bindings = []HTTPBinding{
	{"POST", "/api/v1/workspaces/{id}/skill-reviews"}, {"GET", "/api/v1/workspaces/{id}/skill-reviews"}, {"GET", "/api/v1/skill-reviews/{id}"}, {"DELETE", "/api/v1/skill-reviews/{id}"}, {"POST", "/api/v1/skill-reviews/{id}/cancel"}, {"POST", "/api/v1/skill-reviews/{id}/agents/{index}/retry"}, {"POST", "/api/v1/skill-reviews/{id}/apply"},
	{"POST", "/api/v1/workspaces/{id}/skill-evaluations"}, {"GET", "/api/v1/workspaces/{id}/skill-evaluations"}, {"GET", "/api/v1/workspaces/{id}/skill-sources"}, {"GET", "/api/v1/skill-evaluations/{id}"}, {"DELETE", "/api/v1/skill-evaluations/{id}"}, {"POST", "/api/v1/skill-evaluations/{id}/cancel"}, {"POST", "/api/v1/skill-evaluations/{id}/promote"}, {"GET", "/api/v1/skill-evaluations/{id}/promote-gate"}, {"GET", "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/diff"}, {"GET", "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/score"}, {"GET", "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/proof-pack"}, {"POST", "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/rate"}, {"POST", "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/regression"}, {"POST", "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/agents/{index}/retry"}, {"GET", "/api/v1/settings/skill-eval"}, {"PUT", "/api/v1/settings/skill-eval"},
	{"GET", "/api/v1/workspaces/{id}/golden-tasks"}, {"POST", "/api/v1/workspaces/{id}/golden-tasks"}, {"GET", "/api/v1/golden-tasks/{id}"}, {"PUT", "/api/v1/golden-tasks/{id}"}, {"DELETE", "/api/v1/golden-tasks/{id}"}, {"POST", "/api/v1/golden-tasks/{id}/run"}, {"GET", "/api/v1/workspaces/{id}/eval-matrices"}, {"POST", "/api/v1/workspaces/{id}/eval-matrices"}, {"GET", "/api/v1/eval-matrices/{id}"}, {"POST", "/api/v1/eval-matrices/{id}/cancel"},
}

func HTTPBindings() []HTTPBinding { return append([]HTTPBinding{}, bindings...) }
func (h *Handler) available(b HTTPBinding) bool {
	if strings.Contains(b.Pattern, "skill-reviews") {
		return h.o.Review != nil
	}
	switch b.Pattern {
	case "/api/v1/workspaces/{id}/golden-tasks", "/api/v1/golden-tasks/{id}":
		return true
	case "/api/v1/workspaces/{id}/eval-matrices", "/api/v1/eval-matrices/{id}":
		return b.Method == "GET" || h.o.Eval != nil
	}
	return h.o.Eval != nil
}
func (h *Handler) ActiveBindings() []HTTPBinding {
	out := []HTTPBinding{}
	for _, b := range bindings {
		if h.available(b) {
			out = append(out, b)
		}
	}
	return out
}
func match(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	p := map[string]string{}
	for i, v := range want {
		if strings.HasPrefix(v, "{") {
			if got[i] == "" {
				return nil, false
			}
			key := strings.Trim(v, "{}")
			value, e := url.PathUnescape(got[i])
			if e != nil {
				return nil, false
			}
			p[key] = value
			if !utf8.ValidString(value) && p["_error"] == "" {
				p["_error"] = "Invalid URL: Invalid UTF-8 in `" + key + "`"
			}
		} else if v != got[i] {
			return nil, false
		}
	}
	return p, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, b := range bindings {
		if h.available(b) {
			if _, ok := match(b.Pattern, r.URL.EscapedPath()); ok {
				return true
			}
		}
	}
	return false
}
