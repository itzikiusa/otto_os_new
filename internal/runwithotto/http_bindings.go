package runwithotto

import "net/http"

// HTTPBinding is a copied source protected method/template, not a route grant.
type HTTPBinding struct{ Method, Pattern string }

func HTTPBindings() []HTTPBinding {
	out := make([]HTTPBinding, 0, len(runHTTPRoutes))
	for _, r := range runHTTPRoutes {
		out = append(out, HTTPBinding{r.method, r.path})
	}
	return out
}

// AllowsMethod lets the host preserve router 405-before-auth ordering while
// applying its scratch middleware only to actual protected handler requests.
func (h *HTTPHandler) AllowsMethod(req *http.Request) bool {
	for _, r := range runHTTPRoutes {
		if _, ok := runHTTPMatch(r.path, req.URL.EscapedPath()); ok && (req.Method == r.method || (req.Method == "HEAD" && r.method == "GET")) {
			return true
		}
	}
	return false
}
