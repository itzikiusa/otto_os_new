package daemon

import (
	"net/http"
	"strings"

	"otto/internal/events"
)

// accessChangeFor preserves live_events.rs's original URI-path classifier.
// It deliberately does not decode resource identities or classify preview as a
// write. A global change has both identities nil, distinct from no change.
func accessChangeFor(method, path string) (kind, id *string, hit bool) {
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		return nil, nil, false
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/")
	if !ok {
		return nil, nil, false
	}
	parts := strings.Split(strings.TrimRight(rest, "/"), "/")
	if len(parts) >= 2 && parts[0] == "access" {
		if parts[1] == "groups" || parts[1] == "roles" {
			return nil, nil, true
		}
		if len(parts) == 3 {
			return &parts[1], &parts[2], true
		}
	}
	if len(parts) >= 2 && parts[0] == "users" {
		if len(parts) == 2 || len(parts) == 3 && (parts[2] == "grants" || parts[2] == "plugin-grants") {
			return nil, nil, true
		}
	}
	if len(parts) >= 3 && parts[0] == "workspaces" && parts[2] == "members" {
		return nil, nil, true
	}
	return nil, nil, false
}

// Only classified HTTP writes borrow a status recorder. Unrelated requests,
// including all WebSocket/streaming routes, keep their original writer. Unwrap
// preserves host read/write deadline, full-duplex and hijack control through
// http.ResponseController; FlushError also records an implicit 200 commit.
type accessEventResponse struct {
	http.ResponseWriter
	status    int
	committed bool
}

func (w *accessEventResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *accessEventResponse) WriteHeader(code int) {
	if w.committed {
		return
	}
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.status, w.committed = code, true
	w.ResponseWriter.WriteHeader(code)
}
func (w *accessEventResponse) Write(p []byte) (int, error) {
	if !w.committed {
		w.status, w.committed = http.StatusOK, true
	}
	return w.ResponseWriter.Write(p)
}
func (w *accessEventResponse) FlushError() error {
	if !w.committed {
		w.status, w.committed = http.StatusOK, true
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}
func (w *accessEventResponse) Flush() { _ = w.FlushError() }

// The bus is borrowed from the application. Publication happens only after the
// handler returns a successful response, never before its SQL write completes.
// Missing subscribers/closed bus are best-effort send failures as in source;
// this wrapper owns no worker, subscription or alternate event lifecycle.
func notifyAccessChanges(next http.Handler, bus *events.Bus) http.Handler {
	if next == nil || bus == nil {
		panic("access-change events require the actual handler and application bus")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind, id, hit := accessChangeFor(r.Method, r.URL.EscapedPath())
		if !hit {
			next.ServeHTTP(w, r)
			return
		}
		response := &accessEventResponse{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(response, r)
		if response.status >= 200 && response.status < 300 {
			_, _ = bus.Publish(events.ResourceAccessChanged{Kind: kind, ResourceID: id})
		}
	})
}
