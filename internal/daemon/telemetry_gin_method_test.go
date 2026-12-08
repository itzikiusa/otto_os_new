package daemon

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"strings"
	"testing"
)

type ginMethodSink struct{ spans []telemetry.SpanRecord }

func (*ginMethodSink) Enabled() bool                   { return true }
func (s *ginMethodSink) Record(v telemetry.SpanRecord) { s.spans = append(s.spans, v) }
func TestGinMethodFailureUsesActualCanonicalWinnerWithoutExecutingHandlers(t *testing.T) {
	for _, tc := range []struct{ name, path, want string }{
		{"parameter", "/api/v1/only-get/private-user-secret", "/api/v1/only-get/{id}"},
		{"static-before-other-method-parameter", "/api/v1/mixed/fixed", "/api/v1/mixed/fixed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := newRouter()
			actions := 0
			forbiddenExecution := func(c *gin.Context) { actions++; c.Status(201) }
			router.GET("/api/v1/only-get/:id", forbiddenExecution)
			router.GET("/api/v1/mixed/:id", forbiddenExecution)
			router.POST("/api/v1/mixed/fixed", forbiddenExecution)
			sink := &ginMethodSink{}
			wrapped := telemetryrequest.Wrap(router, func() telemetry.SpanSink { return sink })
			request := httptest.NewRequest("DELETE", tc.path+"?private-query=never-metadata", nil)
			writer := httptest.NewRecorder()
			wrapped.ServeHTTP(writer, request)
			if writer.Code != 405 || writer.Header().Get("Allow") != "GET,HEAD" || writer.Body.Len() != 0 {
				t.Fatalf("original405 behavior changed %d/%q/%q", writer.Code, writer.Header().Get("Allow"), writer.Body.String())
			}
			if actions != 0 {
				t.Fatal("method metadata executed actual/auth/feature handler", actions)
			}
			if writer.Header().Get("x-otto-route") != tc.want {
				t.Errorf("405canonical=%q want=%q", writer.Header().Get("x-otto-route"), tc.want)
			}
			if len(sink.spans) != 1 {
				t.Fatalf("original matched405 must emit one actual server span: %+v", sink.spans)
			}
			span := sink.spans[0]
			if span.Kind != "server" || span.Status != "error" || span.Attributes["http.route"] != tc.want || span.Attributes["http.response.status_code"] != 405 {
				t.Fatalf("405span=%+v", span)
			}
			for _, v := range span.Attributes {
				if s, ok := v.(string); ok && (strings.Contains(s, "private-user-secret") || strings.Contains(s, "private-query")) {
					t.Fatal("privateURL metadata leaked", s)
				}
			}
		})
	}
}
func TestGinUnmatchedStillHasNoCanonicalRequestSpan(t *testing.T) {
	sink := &ginMethodSink{}
	wrapped := telemetryrequest.Wrap(newRouter(), func() telemetry.SpanSink { return sink })
	writer := httptest.NewRecorder()
	wrapped.ServeHTTP(writer, httptest.NewRequest(http.MethodDelete, "/api/v1/not-registered/private", nil))
	if writer.Code != 404 || writer.Header().Get("x-otto-route") != "" || writer.Header().Get("traceparent") != "" || len(sink.spans) != 0 {
		t.Fatal("unmatched request became canonical", writer.Code, sink.spans)
	}
}
