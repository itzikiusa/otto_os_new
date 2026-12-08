package designhallhttp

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

func TestSelectedRouteDesignExistingMatcherPrefixAnd405(t *testing.T) {
	selectedRouteCheck(t, &Handler{}, "TRACE", "/api/v1/design/artifacts/secret-artifact/content", "/api/v1/design/artifacts/{id}/content", 405)
	selectedRouteCheck(t, &AssistHandler{}, "TRACE", "/api/v1/design/artifacts/secret-artifact/variants/secret-version/accept", "/api/v1/design/artifacts/{id}/variants/{version}/accept", 405)
}
