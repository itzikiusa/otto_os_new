package daemon

import (
	"testing"
)

func TestIntegratedTelemetrySourceRoutesAreMounted(t *testing.T) {
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "mounted-telemetry-root", true)
	for _, route := range []struct{ method, path string }{
		{"GET", "config"}, {"PUT", "config"}, {"GET", "status"}, {"GET", "overview"}, {"GET", "suggestions"}, {"POST", "analyze"}, {"POST", "ingest"}, {"GET", "profile"}, {"POST", "profile"}, {"GET", "traces/private-fixture"}, {"POST", "suggestions/private-fixture/dismiss"},
	} {
		t.Run(route.method+route.path, func(t *testing.T) {
			status(t, call(t, f.app.handler, route.method, "/api/v1/telemetry/"+route.path, "", "", nil), 401)
		})
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/telemetry/config", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", "/api/v1/telemetry/status", "", token, nil), 200)
	head := call(t, f.app.handler, "HEAD", "/api/v1/telemetry/config", "", token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal("source HEAD representation contract", head.Header(), head.Body.Len())
	}
}
