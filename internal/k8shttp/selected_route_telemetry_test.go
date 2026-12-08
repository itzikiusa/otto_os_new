package k8shttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"testing"
)

type selectedRouteSink struct{ spans []telemetry.SpanRecord }

func (*selectedRouteSink) Enabled() bool                   { return true }
func (s *selectedRouteSink) Record(v telemetry.SpanRecord) { s.spans = append(s.spans, v) }
func selectedRouteCheck(t *testing.T, h http.Handler, method, path, want string, status int) {
	t.Helper()
	sink := &selectedRouteSink{}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path+"?token=never-record-query", nil)
	telemetryrequest.Wrap(h, func() telemetry.SpanSink { return sink }).ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("route behavior changed: %d %s", w.Code, w.Body.String())
	}
	if len(sink.spans) != 1 {
		t.Fatalf("winning route produced %d request spans, want1", len(sink.spans))
	}
	if got := sink.spans[0].Attributes["http.route"]; got != want {
		t.Fatalf("route=%v want%q", got, want)
	}
	if got := w.Header().Get("x-otto-route"); got != want {
		t.Fatalf("selected route header=%q want%q", got, want)
	}
}
func selectedRouteReject(*http.Request) (auth.Context, error) {
	return auth.Context{}, core.Error{Kind: core.Unauthorized}
}

var _ = context.Background

func TestSelectedRouteExistingLeafMatchers(t *testing.T) {
	monitor, fleet := selectedMonitoringRouteHandlers()
	for _, tc := range []struct {
		h          http.Handler
		path, want string
	}{
		{&registryHandler{}, "/api/v1/k8s/clusters/secret-id/test", "/api/v1/k8s/clusters/{id}/test"},
		{&readsHandler{}, "/api/v1/k8s/clusters/secret-id/pods/secret-ns/secret-name/containers", "/api/v1/k8s/clusters/{id}/pods/{ns}/{name}/containers"},
		{&actionsHandler{}, "/api/v1/k8s/clusters/secret-id/exec", "/api/v1/k8s/clusters/{id}/exec"},
		{&podHandler{}, "/api/v1/k8s/clusters/secret-id/pod-actions/secret-action", "/api/v1/k8s/clusters/{id}/pod-actions/{action_id}"},
		{&logsHandler{}, "/api/v1/k8s/clusters/secret-id/logs", "/api/v1/k8s/clusters/{id}/logs"},
		{monitor, "/api/v1/k8s/clusters/secret-id/monitor/events", "/api/v1/k8s/clusters/{id}/monitor/events"},
		{fleet, "/api/v1/k8s/monitor/fleet/series/batch", "/api/v1/k8s/monitor/fleet/series/batch"},
	} {
		t.Run(tc.want, func(t *testing.T) { selectedRouteCheck(t, tc.h, "TRACE", tc.path, tc.want, 405) })
	}
}
