package daemon

import (
	"context"
	"net/http"
	"otto/internal/telemetry"
	"otto/internal/telemetrycollector"
	"strings"
	"testing"
)

// Exercise the actual composed application and actual bounded Service queue.
// Headless Service.New deliberately owns no collector/export workers: these
// assertions prove HTTP instrumentation, not ClickHouse delivery.
func TestMountedHTTPServerTelemetryPropagationAndConsent(t *testing.T) {
	f := integrated(t, nil)
	_, rootToken := seedAccount(t, f, "request-span-root", true)
	_, viewerToken := seedAccount(t, f, "request-span-viewer", false)
	if f.app.telemetry == nil {
		t.Fatal("actual telemetry runtime missing")
	}
	if err := f.app.telemetry.service.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = true
	service, err := telemetrycollector.New(f.app.usage.engine, t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.app.telemetry.service = service
	const trace = "1234567890abcdef1234567890abcdef"
	const parent = "1234567890abcdef"
	const incoming = "00-" + trace + "-" + parent + "-01"
	for _, tc := range []struct {
		name, method, path, token, header, route string
		timed, linked                            bool
	}{
		{"root", "GET", "/api/v1/auth/me", rootToken, incoming, "/api/v1/auth/me", true, true},
		{"nonroot-still-timed", "GET", "/api/v1/auth/me", viewerToken, incoming, "/api/v1/auth/me", true, true},
		{"auth-failure-still-timed", "GET", "/api/v1/auth/me", "", incoming, "/api/v1/auth/me", true, true},
		{"canonical-template-no-private-id", "DELETE", "/api/v1/auth/tokens/private-user-secret", rootToken, incoming, "/api/v1/auth/tokens/{id}", true, true},
		{"invalid-parent-new-root", "GET", "/api/v1/auth/me", rootToken, "00-00000000000000000000000000000000-" + parent + "-01", "/api/v1/auth/me", true, false},
		{"health-suppressed", "GET", "/api/v1/health", rootToken, incoming, "", false, false},
		{"telemetry-self-suppressed", "GET", "/api/v1/telemetry/status", rootToken, incoming, "", false, false},
		{"unmatched-private-path", "GET", "/api/v1/unmatched-private-user-secret", rootToken, incoming, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := service.Status().Queued
			w := call(t, f.app.handler, tc.method, tc.path, "", tc.token, func(r *http.Request) { r.Header.Set("traceparent", tc.header) })
			actual := w.Header().Get("traceparent")
			route := w.Header().Get("x-otto-route")
			after := service.Status().Queued
			if !tc.timed {
				if actual != "" || route != "" || after != before {
					t.Fatalf("suppressed/unmatched request recorded: header=%q route=%q queue=%d->%d", actual, route, before, after)
				}
				return
			}
			if after != before+1 {
				t.Fatalf("actual HTTP server span not queued exactly once: %d->%d", before, after)
			}
			parts := strings.Split(actual, "-")
			if len(parts) != 4 || parts[0] != "00" || !telemetry.ValidID(parts[1], 32) || !telemetry.ValidID(parts[2], 16) || parts[3] != "01" {
				t.Fatalf("missing/invalid actual server traceparent: %q", actual)
			}
			if tc.linked && (parts[1] != trace || parts[2] == parent) {
				t.Fatalf("server child did not preserve incoming trace with fresh span: %q", actual)
			}
			if !tc.linked && parts[1] == trace {
				t.Fatal("invalid incoming parent adopted")
			}
			if route != tc.route || strings.Contains(route, "private-user-secret") {
				t.Fatalf("canonical route metadata=%q want=%q", route, tc.route)
			}
		})
	}
	cfg.Enabled = false
	if err := service.Configure(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	w := call(t, f.app.handler, "GET", "/api/v1/auth/me", "", rootToken, func(r *http.Request) { r.Header.Set("traceparent", incoming) })
	if w.Header().Get("traceparent") != "" || w.Header().Get("x-otto-route") != "" || service.Status().Queued != 0 {
		t.Fatal("disabled consent still instruments HTTP requests")
	}
}
