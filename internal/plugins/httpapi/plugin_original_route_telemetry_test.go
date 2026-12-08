package httpapi

import (
	"net/http"
	"testing"
)

// Exercise the real transport matcher and its real refusal paths. The source
// registers base, slash and wildcard separately; request values are never labels.
func TestSelectedRoutePluginOriginalBindingDescriptors(t *testing.T) {
	h := http.HandlerFunc((&Handler{}).serveHTTP)
	for _, tc := range []struct {
		name, method, path, want string
		status                   int
	}{
		{"proxy base", "GET", "/api/v1/plugins/secret-slug", "/api/v1/plugins/{slug}", 401},
		{"proxy wildcard original rest", "GET", "/api/v1/plugins/secret-slug/private/item", "/api/v1/plugins/{slug}/{*rest}", 401},
		{"assets base", "TRACE", "/plugins/secret-slug/ui", "/plugins/{slug}/ui", 405},
		{"assets slash", "TRACE", "/plugins/secret-slug/ui/", "/plugins/{slug}/ui/", 405},
		{"assets wildcard", "TRACE", "/plugins/secret-slug/ui/assets/private.js", "/plugins/{slug}/ui/{*path}", 405},
		{"grants original id", "GET", "/api/v1/users/secret-user/plugin-grants", "/api/v1/users/{id}/plugin-grants", 401},
	} {
		t.Run(tc.name, func(t *testing.T) { selectedRouteCheck(t, h, tc.method, tc.path, tc.want, tc.status) })
	}
}
