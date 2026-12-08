package daemon

import (
	"context"
	"net/http"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"regexp"
	"testing"
)

type daemonOriginalLabelSink struct{ spans []telemetry.SpanRecord }

func (*daemonOriginalLabelSink) Enabled() bool                   { return true }
func (s *daemonOriginalLabelSink) Record(v telemetry.SpanRecord) { s.spans = append(s.spans, v) }

// Real mounted selectors and actual middleware; no URL router is mocked.
// Only the inspection sink is substituted, and no credential authorizes work.
func TestMountedDaemonOriginalOperationLabels(t *testing.T) {
	f := integrated(t, nil)
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = false
	if err := f.app.telemetry.service.Configure(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	placeholders := regexp.MustCompile(`\{[^}]+\}`)
	for _, tc := range []struct{ name, method, canonical, operation string }{
		{"review-0", "POST", "/api/v1/workspaces/{ws}/__e2e/review", "http.post.workspaces..ws....e2e.review"},
		{"findings-1", "POST", "/api/v1/workspaces/{ws}/__e2e/findings", "http.post.workspaces..ws....e2e.findings"},
		{"decide-2", "POST", "/api/v1/workspaces/{wid}/workgraph/approvals/{aid}/decide", "http.post.workspaces..wid..workgraph.approvals..aid..decide"},
		{"report-3", "GET", "/api/v1/scheduled-tasks/runs/{run_id}/report", "http.get.scheduled-tasks.runs..run.id..report"},
		{"cancel-4", "POST", "/api/v1/scheduled-tasks/runs/{run_id}/cancel", "http.post.scheduled-tasks.runs..run.id..cancel"},
		{"repo-rules-5", "GET", "/api/v1/workspaces/{ws}/repo-rules", "http.get.workspaces..ws..repo-rules"},
		{"cancel-6", "POST", "/api/v1/connections/{id}/sftp/transfers/{transfer_id}/cancel", "http.post.connections..id..sftp.transfers..transfer.id..cancel"},
		{"unchanged-memory", "GET", "/api/v1/workspaces/{ws}/memories", "http.get.workspaces..ws..memories"},
		{"unchanged-auth", "GET", "/api/v1/auth/me", "http.get.auth.me"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &daemonOriginalLabelSink{}
			actual := telemetryrequest.Wrap(f.app.handler, func() telemetry.SpanSink { return sink })
			path := placeholders.ReplaceAllString(tc.canonical, "private-original-label") + "?not-route=private-query"
			w := call(t, actual, tc.method, path, "", "", func(r *http.Request) {
				r.Header.Set("traceparent", "00-1234567890abcdef1234567890abcdef-1234567890abcdef-01")
			})
			if w.Code < 400 || w.Code >= 500 {
				t.Fatalf("no credential may authorize fixture work: status=%d", w.Code)
			}
			if got := w.Header().Get("x-otto-route"); got != tc.canonical {
				t.Fatalf("original selected template changed: got=%q want=%q", got, tc.canonical)
			}
			if len(sink.spans) != 1 {
				t.Fatalf("actual selected request recorded %d spans want1", len(sink.spans))
			}
			span := sink.spans[0]
			if span.Name != tc.operation || span.Attributes["http.route"] != tc.canonical {
				t.Fatalf("original telemetry identity changed: span=%+v want=%s", span, tc.operation)
			}
			if span.Kind != "server" || span.ParentSpanID == nil || *span.ParentSpanID != "1234567890abcdef" {
				t.Fatalf("actual selected request lost parent: %+v", span)
			}
			if err := span.Validate(); err != nil {
				t.Fatalf("actual normal-method server span invalid: %v", err)
			}
		})
	}
}
