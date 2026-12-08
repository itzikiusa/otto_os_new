package apiclienthttp

import "testing"

func TestHandlesHTTPOnlyConcreteSourceRESTShapes(t *testing.T) {
	base := "/api/v1/workspaces/w/api-client/"
	for _, tail := range []string{"cookies", "collections", "collections/x", "collections/x/openapi", "requests", "requests/summaries", "requests/x", "environments", "environments/x", "environments/x/activate", "storage", "storage/prune", "history", "history/summaries", "history/x", "automations", "automations/x", "automation-runs", "automation-runs/x", "execute", "overview", "responses/x/raw", "requests/x/execute", "automations/x/run", "automations/x/runs", "automation-runs/x/cancel"} {
		if !HandlesHTTP(base + tail) {
			t.Errorf("lost actual route %s", tail)
		}
	}
	if !HandlesHTTP("/api/v1/api-client/import-curl") {
		t.Fatal("lost import-curl")
	}
	for _, path := range []string{base + "collections/", base + "collections//openapi", base + "execute/", base + "history//", base + "requests/x/execute/extra", base + "grpc/describe", base + "oauth2/token", base + "automations/x/run/extra", base + "automation-runs/x/cancel/extra", base + "responses//raw", base + "requests/x/extra", base + "unknown", "/api/v1/workspaces//api-client/requests", "/api/v1/api-client/import-curl/"} {
		if HandlesHTTP(path) {
			t.Errorf("claimed absent/adjacent route %s", path)
		}
	}
	if !HandlesHTTP(base + "requests/a%2Fb") {
		t.Fatal("encoded slash must remain one source path segment")
	}
}

// Source global feature_guard runs before the handler's Axum Path extractor.
// Invalid UTF-8 in a path cannot bypass the caller's earlier credential floor.
func TestHTTPSourceAdmissionBeforePathExtractor(t *testing.T) {
	h := setupHTTP(t)
	path := "/api/v1/workspaces/w1/api-client/requests/%FF"
	for _, tc := range []struct {
		token string
		want  int
	}{{"", 401}, {"scoped", 403}, {"root", 400}} {
		w := call(h, "GET", path, tc.token, "")
		if w.Code != tc.want {
			t.Errorf("token %q: HTTP%d, want%d: %s", tc.token, w.Code, tc.want, w.Body.String())
		}
	}
}
