package daemon

import "testing"

// Construct the actual application with private adapters and an unbound callback
// origin; these recorder-only requests never start a listener, session or tool.
func TestAgentUIActualAppProtectedMethodFallback(t *testing.T) {
	f, token := capabilityActualAppFixture(t)
	for _, tc := range []struct {
		name, method, path, body, credential string
		want                                 int
		allow                                string
	}{
		{"anonymous_catalog_post", "POST", "/api/v1/ui/commands/catalog", "{", "", 401, ""},
		{"anonymous_session_get", "GET", "/api/v1/sessions/missing/ui-control", "", "", 401, ""},
		{"invalid_credential_catalog", "POST", "/api/v1/ui/commands/catalog", "{", "invalid-token", 401, ""},
		{"authorized_catalog_post", "POST", "/api/v1/ui/commands/catalog", "{", token, 405, "GET,HEAD"},
		{"authorized_session_get", "GET", "/api/v1/sessions/missing/ui-control", "", token, 405, "POST"},
		{"authorized_result_get", "GET", "/api/v1/ui/commands/missing/result", "", token, 405, "POST"},
		{"anonymous_malformed_grant", "POST", "/api/v1/sessions/missing/ui-control", "{", "", 401, ""},
		{"authorized_malformed_grant", "POST", "/api/v1/sessions/missing/ui-control", "{", token, 400, ""},
		{"anonymous_unknown_catalog_child", "POST", "/api/v1/ui/commands/catalog/extra", "{", "", 404, ""},
		{"authorized_unknown_catalog_child", "POST", "/api/v1/ui/commands/catalog/extra", "{", token, 404, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := call(t, f.app.handler, tc.method, tc.path, tc.body, tc.credential, nil)
			status(t, response, tc.want)
			if got := response.Header().Get("Allow"); got != tc.allow {
				t.Fatalf("Allow %q want %q", got, tc.allow)
			}
		})
	}
	head := call(t, f.app.handler, "HEAD", "/api/v1/sessions/missing/ui-control", "", token, nil)
	status(t, head, 405)
	if head.Body.Len() != 0 || head.Header().Get("Allow") != "POST" {
		t.Fatal("HEAD fallback body/Allow", head.Body.String(), head.Header())
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/ui/commands/catalog", "", token, nil), 200)
}
