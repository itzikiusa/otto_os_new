package daemon

import (
	"context"
	"io"
	"net/http"
	"otto/internal/telemetry"
	"otto/internal/telemetrycollector"
	"strings"
	"sync/atomic"
	"testing"
)

type composedMethodBody struct{ reads atomic.Int64 }

func (b *composedMethodBody) Read([]byte) (int, error) { b.reads.Add(1); return 0, io.EOF }
func (*composedMethodBody) Close() error               { return nil }
func TestActualComposed405PreservesMethodContractAndRecordsCanonicalSpan(t *testing.T) {
	f := integrated(t, nil)
	_, _ = seedAccount(t, f, "composed-method-root", true)
	if f.app.telemetry == nil {
		t.Fatal("actual telemetry runtime missing")
	}
	if err := f.app.telemetry.service.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = true
	sink, err := telemetrycollector.New(f.app.usage.engine, t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.app.telemetry.service = sink
	const trace = "1234567890abcdef1234567890abcdef"
	const parent = "1234567890abcdef"
	const incoming = "00-" + trace + "-" + parent + "-01"
	for _, tc := range []struct{ name, method, path, allow, route string }{
		{"public-post-only", "GET", "/api/v1/auth/login", "POST", "/api/v1/auth/login"},
		{"actual-get-head", "PATCH", "/api/v1/auth/me", "GET,HEAD", "/api/v1/auth/me"},
		{"private-user-original-method-order", "PUT", "/api/v1/users/private-user-secret", "PATCH,DELETE", "/api/v1/users/{id}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &composedMethodBody{}
			before := sink.Status().Queued
			w := call(t, f.app.handler, tc.method, tc.path+"?private-query=never-metadata", "", "", func(r *http.Request) {
				r.Body = body
				r.ContentLength = -1
				r.Header.Set("traceparent", incoming)
				r.Header.Set("Content-Type", "application/json")
			})
			if w.Code != 405 || w.Body.Len() != 0 || w.Header().Get("Allow") != tc.allow {
				t.Fatalf("existing production405 contract changed status=%d allow=%q body=%q", w.Code, w.Header().Get("Allow"), w.Body.String())
			}
			if body.reads.Load() != 0 {
				t.Fatal("method annotation entered original request body/auth/action", body.reads.Load())
			}
			if got := w.Header().Get("x-otto-route"); got != tc.route {
				t.Errorf("actual composed405 canonical=%q want=%q", got, tc.route)
			}
			parts := strings.Split(w.Header().Get("traceparent"), "-")
			if len(parts) != 4 || parts[0] != "00" || parts[1] != trace || !telemetry.ValidID(parts[2], 16) || parts[2] == parent || parts[3] != "01" {
				t.Errorf("actual composed405 server child header missing or invalid: %q", w.Header().Get("traceparent"))
			}
			if after := sink.Status().Queued; after != before+1 {
				t.Errorf("actual composed405 did not queue exactly one real server span: %d→%d", before, after)
			}
			for _, name := range []string{"x-otto-route", "traceparent"} {
				v := w.Header().Get(name)
				if strings.Contains(v, "private-user-secret") || strings.Contains(v, "private-query") {
					t.Fatal("private URL escaped into metadata", name)
				}
			}
		})
	}
	for _, tc := range []struct {
		name, method, path string
		status             int
	}{
		{"unknown404", "DELETE", "/api/v1/no-actual-binding/private-user-secret", 404},
		{"outer-cors-options", "OPTIONS", "/api/v1/auth/login", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &composedMethodBody{}
			before := sink.Status().Queued
			w := call(t, f.app.handler, tc.method, tc.path+"?private-query=none", "", "", func(r *http.Request) { r.Body = body; r.Header.Set("traceparent", incoming) })
			if w.Code != tc.status || w.Header().Get("x-otto-route") != "" || w.Header().Get("traceparent") != "" || sink.Status().Queued != before || body.reads.Load() != 0 {
				t.Fatal("unknown/preflight request gained timing or body action", w.Code, w.Header().Get("x-otto-route"), before, sink.Status().Queued)
			}
		})
	}
}
