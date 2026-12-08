package mcphttp

import (
	"net/http/httptest"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"strings"
	"testing"
)

// The existing actual outward fixture owns its real route, authentication,
// profile repository and runtime. Database profile denies wait_session before
// runtime Invoke, so no waiter/remote operation is started by these requests.
func TestSelectedRouteMCPProfileDeniedWaitUsesOriginalParsedBodySuppression(t *testing.T) {
	f := newOutwardFixture(t)
	for _, tc := range []struct {
		name, body    string
		auth          bool
		status, spans int
		denial        bool
	}{
		{"prefixed waiter", `{"id":1,"method":"tools/call","params":{"name":"otto.wait_session"}}`, true, 200, 0, true},
		{"bare waiter", `{"id":2,"method":"tools/call","params":{"name":"wait_session"}}`, true, 200, 0, true},
		{"mixed batch", `[{"id":3,"method":"ping"},{"id":4,"method":"tools/call","params":{"name":"otto.wait_session"}}]`, true, 200, 0, true},
		{"notification waiter", `{"method":"tools/call","params":{"name":"otto.wait_session"}}`, true, 202, 0, false},
		{"double prefix control", `{"id":5,"method":"tools/call","params":{"name":"otto.otto.wait_session"}}`, true, 200, 1, true},
		{"method control", `{"id":6,"method":"ping","params":{"name":"otto.wait_session"}}`, true, 200, 1, false},
		{"nested batch is not recursively scanned", `[[{"id":7,"method":"tools/call","params":{"name":"otto.wait_session"}}]]`, true, 200, 1, false},
		{"malformed JSON control", `{"method":"tools/call","params":{"name":"otto.wait_session"}`, true, 400, 1, false},
		{"unauthenticated control", `{"id":8,"method":"tools/call","params":{"name":"otto.wait_session"}}`, false, 401, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &selectedRouteSink{}
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/api/v1/mcp/http?profile=database", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			if tc.auth {
				r.Header.Set("Authorization", "Bearer "+f.tokens["root"])
			}
			telemetryrequest.Wrap(f.handler, func() telemetry.SpanSink { return sink }).ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("existing profile/auth/RPC status changed: %d %s", w.Code, w.Body.String())
			}
			if tc.denial && (!strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), "Database")) {
				t.Fatal("actual Database profile denial missing", w.Body.String())
			}
			if len(sink.spans) != tc.spans {
				t.Fatalf("request spans=%d want%d after actual profile/auth/RPC handling", len(sink.spans), tc.spans)
			}
			for _, span := range sink.spans {
				if span.Attributes["http.route"] != "/api/v1/mcp/http" {
					t.Fatal("noncanonical route", span.Attributes)
				}
			}
		})
	}
}
