package telemetryrequest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/telemetry"
	"strings"
	"testing"
)

type recordSink struct {
	enabled bool
	spans   []telemetry.SpanRecord
}

func (s *recordSink) Enabled() bool { return s.enabled }
func (s *recordSink) Record(v telemetry.SpanRecord) {
	if s.enabled {
		s.spans = append(s.spans, v)
	}
}
func TestRequestServerRecordAndContextChildren(t *testing.T) {
	s := &recordSink{enabled: true}
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SelectedRoute(r, "/api/v1/workspaces/{ws}/repos/{id}")
		_, err := telemetry.MeasureResult(r.Context(), "db.read", func(context.Context) (int, error) { return 3, nil })
		if err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(201)
	}), func() telemetry.SpanSink { return s })
	r := httptest.NewRequest("POST", "/api/v1/workspaces/private-name/repos/private-id?token=private-query", nil)
	r.Header.Set("traceparent", "00-1234567890abcdef1234567890abcdef-1234567890abcdef-01")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if len(s.spans) != 2 {
		t.Fatalf("real emitted child+server spans=%+v", s.spans)
	}
	child, server := s.spans[0], s.spans[1]
	if server.Kind != "server" || server.TraceID != "1234567890abcdef1234567890abcdef" || server.ParentSpanID == nil || *server.ParentSpanID != "1234567890abcdef" || server.Status != "ok" || server.Component != "git" || server.Name != "http.post.workspaces..ws..repos..id." {
		t.Fatalf("server metadata %+v", server)
	}
	if child.TraceID != server.TraceID || child.ParentSpanID == nil || *child.ParentSpanID != server.SpanID || child.Component != "git" {
		t.Fatalf("actual scoped operation child %+v, server %+v", child, server)
	}
	if server.Attributes["http.route"] != "/api/v1/workspaces/{ws}/repos/{id}" || server.Attributes["http.request.method"] != "POST" || server.Attributes["http.response.status_code"] != 201 {
		t.Fatalf("allowlisted attributes=%+v", server.Attributes)
	}
	if w.Header().Get("traceparent") != "00-"+server.TraceID+"-"+server.SpanID+"-01" || w.Header().Get("x-otto-route") != "/api/v1/workspaces/{ws}/repos/{id}" {
		t.Fatal("actual response lineage missing")
	}
	if err := server.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, v := range server.Attributes {
		if text, ok := v.(string); ok && strings.Contains(text, "private") {
			t.Fatal("raw URL leaked", v)
		}
	}
}
func TestRequestOriginalSuppressionConsentAndUnknownRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, route, upgrade string
		enabled, mark        bool
	}{
		{"disabled", "/api/v1/repos", "", false, false}, {"unmatched", "", "", true, false},
		{"health", "/api/v1/health", "", true, false}, {"self", "/api/v1/telemetry/status", "", true, false},
		{"wait", "/api/v1/sessions/{id}/wait", "", true, false}, {"websocket", "/api/v1/ws/events", "", true, false},
		{"upgrade", "/api/v1/repos", "WebSocket", true, false}, {"dynamic-long-poll", "/api/v1/mcp/otto-tools/invoke", "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &recordSink{enabled: tc.enabled}
			calls := 0
			h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				SelectedRoute(r, tc.route)
				if tc.mark {
					Suppress(r.Context())
				}
				_, _ = w.Write([]byte("unchanged"))
			}), func() telemetry.SpanSink { return s })
			r := httptest.NewRequest("GET", "/private", nil)
			r.Header.Set("Upgrade", tc.upgrade)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if calls != 1 || w.Body.String() != "unchanged" || len(s.spans) != 0 {
				t.Fatalf("suppression altered work or recorded spans %+v", s.spans)
			}
			if !tc.mark && (w.Header().Get("traceparent") != "" || w.Header().Get("x-otto-route") != "") {
				t.Fatal("suppressed request exposes timing headers")
			}
		})
	}
}
func TestRequestStrictW3CAndFreshParent(t *testing.T) {
	valid := "00-1234567890abcdef1234567890abcdef-1234567890abcdef-01"
	for _, header := range []string{"", strings.Replace(valid, "00-", "01-", 1), strings.ToUpper(valid), valid + "-extra", strings.Replace(valid, "1234567890abcdef1234567890abcdef", strings.Repeat("0", 32), 1), strings.Replace(valid, "-1234567890abcdef-", "-0000000000000000-", 1), strings.TrimSuffix(valid, "01") + "zz"} {
		s := &recordSink{enabled: true}
		h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { SelectedRoute(r, "/api/v1/repos") }), func() telemetry.SpanSink { return s })
		r := httptest.NewRequest("GET", "/api/v1/repos", nil)
		r.Header.Set("traceparent", header)
		h.ServeHTTP(httptest.NewRecorder(), r)
		if len(s.spans) != 1 || s.spans[0].ParentSpanID != nil || s.spans[0].TraceID == "1234567890abcdef1234567890abcdef" {
			t.Fatalf("invalid parent adopted %q: %+v", header, s.spans)
		}
	}
}
func TestRequestCompletionCancellationAndPanicExactlyOnce(t *testing.T) {
	for _, mode := range []string{"implicit", "error", "cancelled", "panic", "informational"} {
		t.Run(mode, func(t *testing.T) {
			s := &recordSink{enabled: true}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				SelectedRoute(r, "/api/v1/repos")
				switch mode {
				case "error":
					w.WriteHeader(503)
					w.WriteHeader(200)
				case "cancelled":
					cancel()
				case "panic":
					panic("original handler panic")
				case "informational":
					w.WriteHeader(103)
					w.WriteHeader(202)
				default:
					_, _ = w.Write([]byte("body"))
				}
			}), func() telemetry.SpanSink { return s })
			func() {
				defer func() {
					v := recover()
					if mode == "panic" && v != "original handler panic" {
						t.Fatalf("panic swallowed/changed %v", v)
					}
					if mode != "panic" && v != nil {
						panic(v)
					}
				}()
				h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/repos", nil).WithContext(ctx))
			}()
			wantStatus, wantCode := "ok", 200
			switch mode {
			case "error":
				wantStatus, wantCode = "error", 503
			case "cancelled", "panic":
				wantStatus, wantCode = "cancelled", 499
			case "informational":
				wantCode = 202
			}
			if len(s.spans) != 1 || s.spans[0].Status != wantStatus || s.spans[0].Attributes["http.response.status_code"] != wantCode {
				t.Fatalf("completion %+v want %s/%d", s.spans, wantStatus, wantCode)
			}
		})
	}
}

type basicWriter struct {
	header http.Header
	data   strings.Builder
	code   int
}

func (w *basicWriter) Header() http.Header         { return w.header }
func (w *basicWriter) Write(p []byte) (int, error) { return w.data.Write(p) }
func (w *basicWriter) WriteHeader(n int)           { w.code = n }
func TestRequestWriterCapabilitiesAndResponseController(t *testing.T) {
	s := &recordSink{enabled: true}
	plain := &basicWriter{header: make(http.Header)}
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SelectedRoute(r, "/api/v1/repos")
		if _, ok := w.(http.Flusher); ok {
			t.Fatal("invented Flusher")
		}
		if _, ok := w.(http.Hijacker); ok {
			t.Fatal("invented Hijacker")
		}
		if _, ok := w.(http.Pusher); ok {
			t.Fatal("invented Pusher")
		}
		if !errors.Is(http.NewResponseController(w).Flush(), http.ErrNotSupported) {
			t.Fatal("unsupported controller changed")
		}
		_, _ = io.WriteString(w, "unchanged")
	}), func() telemetry.SpanSink { return s })
	h.ServeHTTP(plain, httptest.NewRequest("GET", "/api/v1/repos", nil))
	if plain.data.String() != "unchanged" {
		t.Fatal("body changed")
	}
	w := httptest.NewRecorder()
	h = Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SelectedRoute(r, "/api/v1/repos")
		if _, ok := w.(http.Flusher); !ok {
			t.Fatal("lost real Flusher")
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, "stream")
	}), func() telemetry.SpanSink { return s })
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/repos", nil))
	if !w.Flushed || w.Body.String() != "stream" {
		t.Fatal("flush/stream changed")
	}
}
