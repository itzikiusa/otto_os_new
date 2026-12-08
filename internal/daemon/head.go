package daemon

import "net/http"

// Source Axum suppresses HEAD bodies after the route and its middleware finish,
// including authentication errors emitted before a feature handler is reached.
type headBodyWriter struct{ http.ResponseWriter }

func (w headBodyWriter) Write(data []byte) (int, error) { return len(data), nil }
func (w headBodyWriter) Unwrap() http.ResponseWriter    { return w.ResponseWriter }

func suppressHeadBodies(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w = headBodyWriter{w}
		}
		next.ServeHTTP(w, r)
	})
}
