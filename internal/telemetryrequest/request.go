// Package telemetryrequest links real matched HTTP requests to application
// telemetry. Route selectors supply their winning static template; this layer
// never classifies raw URLs or changes authentication or request bodies.
package telemetryrequest

import (
	"context"
	"fmt"
	"net/http"
	"otto/internal/rusthash"
	"otto/internal/telemetry"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type requestKey struct{}
type requestSpan struct {
	sink       telemetry.SpanSink
	writer     http.ResponseWriter
	span       telemetry.SpanRecord
	started    time.Time
	selected   bool
	suppressed atomic.Bool
	finished   sync.Once
}

// Wrap borrows the current sink; it starts no goroutine and owns no transport.
// The callback allows the composition root's actual service lifetime to remain
// authoritative instead of capturing a stale service across retirement.
func Wrap(next http.Handler, current func() telemetry.SpanSink) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sink := current()
		if sink == nil || !sink.Enabled() || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			next.ServeHTTP(w, r)
			return
		}
		state := &requestSpan{sink: sink, writer: w, started: time.Now(), span: telemetry.NewSpanRecord("http.request", "server", 0)}
		if trace, parent, ok := traceParent(r.Header.Get("traceparent")); ok {
			state.span.TraceID = trace
			state.span.ParentSpanID = &parent
		}
		recorder := &responseWriter{ResponseWriter: w, status: http.StatusOK}
		r = r.WithContext(context.WithValue(r.Context(), requestKey{}, state))
		completed := false
		defer func() {
			code := recorder.status
			if !completed {
				code = 499
			}
			state.finish(r.Context(), code)
		}()
		next.ServeHTTP(preserveCapabilities(recorder), r)
		completed = true
	})
}

// finish is shared by ordinary handler completion and explicitly established
// streaming responses. Once a response exists, later body cancellation/errors
// cannot replace or duplicate the source's already-completed request span.
func (state *requestSpan) finish(ctx context.Context, code int) {
	if !state.selected || state.suppressed.Load() {
		return
	}
	state.finished.Do(func() {
		if state.suppressed.Load() {
			return
		}
		if ctx.Err() != nil {
			code = 499
		}
		state.span.DurationMS = time.Since(state.started).Seconds() * 1000
		state.span.Status = "ok"
		if code == 499 {
			state.span.Status = "cancelled"
		} else if code >= 400 {
			state.span.Status = "error"
		}
		state.span.Attributes["http.response.status_code"] = code
		state.sink.Record(state.span)
	})
}

// ResponseReady marks only a source-proven streaming response construction
// boundary, after successful establishment and before body polling. Ordinary
// JSON handlers must retain deferred completion. The status is the constructed
// response's status, not a later transport/body outcome. Cancellation before
// establishment is still recorded as499 by the shared finalizer.
func ResponseReady(ctx context.Context, status int) {
	if state, ok := ctx.Value(requestKey{}).(*requestSpan); ok {
		state.finish(ctx, status)
	}
}

// SelectedRoute must run at the actual winning route decision before admission
// and handler work. The shared context pointer survives WithContext clones;
// scoping the selected request also links its measured application operations.
func SelectedRoute(r *http.Request, pattern string) {
	state, _ := r.Context().Value(requestKey{}).(*requestSpan)
	if state == nil || state.selected || pattern == "" {
		return
	}
	route := canonicalRoute(pattern)
	if untimed(route) || !state.sink.Enabled() {
		return
	}
	span := &state.span
	span.Component = component(route)
	name := "http." + strings.ToLower(r.Method) + "."
	for _, c := range strings.TrimPrefix(route, "/api/v1/") {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' {
			name += strings.ToLower(string(c))
		} else {
			name += "."
		}
	}
	if len(name) > 96 {
		hash := rusthash.HashString(name)
		name = name[:78] + fmt.Sprintf(".%016x", hash)
	}
	span.Name = name
	span.Kind = "server"
	span.Attributes["http.request.method"] = r.Method
	span.Attributes["http.route"] = route
	state.selected = true
	state.writer.Header().Set("traceparent", "00-"+span.TraceID+"-"+span.SpanID+"-01")
	state.writer.Header().Set("x-otto-route", route)
	*r = *r.WithContext(telemetry.Scope(r.Context(), state.sink, *span))
}

// Suppress excludes a dynamic operation whose duration is not request latency,
// e.g. MCP wait_session, on both ordinary completion and cancellation.
func Suppress(ctx context.Context) {
	if state, ok := ctx.Value(requestKey{}).(*requestSpan); ok {
		state.suppressed.Store(true)
	}
}
func traceParent(value string) (string, string, bool) {
	parts := strings.Split(value, "-")
	if len(parts) != 4 || parts[0] != "00" || !telemetry.ValidID(parts[1], 32) || !telemetry.ValidID(parts[2], 16) || len(parts[3]) != 2 {
		return "", "", false
	}
	for _, c := range parts[3] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", "", false
		}
	}
	return parts[1], parts[2], true
}
func canonicalRoute(pattern string) string {
	parts := strings.Split(pattern, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, ":") {
			parts[i] = "{" + p[1:] + "}"
		} else if strings.HasPrefix(p, "*") {
			parts[i] = "{*" + p[1:] + "}"
		}
	}
	return strings.Join(parts, "/")
}
func untimed(route string) bool {
	return strings.Contains(route, "/telemetry/") || strings.HasSuffix(route, "/health") || route == "/api/v1/sessions/{id}/wait" || strings.Contains(route, "/ws/")
}
func component(route string) string {
	parts := strings.Split(strings.TrimPrefix(strings.TrimPrefix(route, "/api/v1/"), "/"), "/")
	name := parts[0]
	if name == "workspaces" && len(parts) > 2 {
		name = parts[2]
	}
	switch name {
	case "sessions":
		return "agents"
	case "repos":
		return "git"
	case "connections", "db":
		return "database"
	case "k8s":
		return "kubernetes"
	case "api-client":
		return "api"
	case "":
		return "server"
	}
	if strings.HasPrefix(name, "{") {
		return "server"
	}
	return name
}
