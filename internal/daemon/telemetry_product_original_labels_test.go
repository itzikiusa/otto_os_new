package daemon

import (
	"context"
	"net/http"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"regexp"
	"strings"
	"testing"
)

type productOriginalLabelSink struct{ spans []telemetry.SpanRecord }

func (*productOriginalLabelSink) Enabled() bool                   { return true }
func (s *productOriginalLabelSink) Record(v telemetry.SpanRecord) { s.spans = append(s.spans, v) }

// The entire real application selects its actual registered route. The outer
// real middleware records to an inspectable sink; the ordinary inner collector
// remains disabled. No route matcher or successful service action is replaced.
func TestMountedProductOriginalOperationLabels(t *testing.T) {
	f := integrated(t, nil)
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = false
	if err := f.app.telemetry.service.Configure(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	placeholder := regexp.MustCompile(`\{[^}]+\}`)
	for _, tc := range []struct{ name, method, canonical, operation string }{
		{"lenses", "GET", "/api/v1/workspaces/{id}/product/lenses", "http.get.workspaces..id..product.lenses"},
		{"save-plan", "POST", "/api/v1/workspaces/{id}/product/stories/{sid}/plan", "http.post.workspaces..id..product.stories..sid..plan"},
		{"analyze", "POST", "/api/v1/workspaces/{id}/product/stories/{sid}/analyze", "http.post.workspaces..id..product.stories..sid..analyze"},
		{"rewrite", "POST", "/api/v1/workspaces/{id}/product/stories/{sid}/rewrite", "http.post.workspaces..id..product.stories..sid..rewrite"},
		{"testcases", "POST", "/api/v1/workspaces/{id}/product/stories/{sid}/testcases/generate", "http.post.workspaces..id..product.stories..sid..testcases.generate"},
		{"generate-plan", "POST", "/api/v1/workspaces/{id}/product/stories/{sid}/plan/generate", "http.post.workspaces..id..product.stories..sid..plan.generate"},
		{"inject-session", "POST", "/api/v1/workspaces/{id}/product/stories/{sid}/inject-session", "http.post.workspaces..id..product.stories..sid..inject-session"},
		{"product-collection-retains-ws", "GET", "/api/v1/workspaces/{ws}/product/stories", "http.get.workspaces..ws..product.stories"},
		{"memory-collection-retains-ws", "GET", "/api/v1/workspaces/{ws}/memories", "http.get.workspaces..ws..memories"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &productOriginalLabelSink{}
			actual := telemetryrequest.Wrap(f.app.handler, func() telemetry.SpanSink { return sink })
			path := placeholder.ReplaceAllString(tc.canonical, "private-original-label") + "?private-query=not-route-metadata"
			w := call(t, actual, tc.method, path, "", "", func(r *http.Request) {
				r.Header.Set("traceparent", "00-1234567890abcdef1234567890abcdef-1234567890abcdef-01")
			})
			if w.Code < 400 || w.Code >= 500 {
				t.Fatalf("unauthenticated control reached an action/internal failure: %d", w.Code)
			}
			if got := w.Header().Get("x-otto-route"); got != tc.canonical {
				t.Fatalf("original matched route lost: got=%q want=%q", got, tc.canonical)
			}
			if len(sink.spans) != 1 {
				t.Fatalf("actual selected handler recorded %d spans want1", len(sink.spans))
			}
			span := sink.spans[0]
			if span.Name != tc.operation {
				t.Fatalf("original operation grouping changed: got=%q want=%q", span.Name, tc.operation)
			}
			if span.Attributes["http.route"] != tc.canonical {
				t.Fatalf("original route attribute changed: %+v", span.Attributes)
			}
			if span.Kind != "server" || span.ParentSpanID == nil || *span.ParentSpanID != "1234567890abcdef" {
				t.Fatalf("actual parent propagation missing: %+v", span)
			}
			if err := span.Validate(); err != nil {
				t.Fatalf("actual normal-method server span invalid: %v", err)
			}
			if strings.Contains(span.Name, "private-") || strings.Contains(w.Header().Get("x-otto-route"), "private-") {
				t.Fatal("private input leaked into operation labels")
			}
		})
	}
}
