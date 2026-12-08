package hostguard

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Source origin policy intentionally performs literal string checks rather
// than broadening origins with URL canonicalization or outbound-IP policy.
func unconditionalOrigin(origin string) bool {
	if origin == "tauri://localhost" || origin == "http://tauri.localhost" {
		return true
	}
	rest, ok := httpOriginRest(origin)
	if !ok {
		return false
	}
	host := rest
	if end := strings.IndexByte(rest, ']'); end >= 0 {
		host = rest[:end+1]
	} else if i := strings.IndexByte(rest, ':'); i >= 0 {
		host = rest[:i]
	}
	return host == "localhost" || host == "127.0.0.1" || host == "[::1]" || strings.HasSuffix(host, ".localhost")
}
func httpOriginRest(origin string) (string, bool) {
	if rest, ok := strings.CutPrefix(origin, "http://"); ok {
		return rest, true
	}
	if rest, ok := strings.CutPrefix(origin, "https://"); ok {
		return rest, true
	}
	return "", false
}
func privateLANHost(host string) bool {
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() {
		return false
	}
	b := ip.As4()
	return b[0] == 10 || b[0] == 172 && b[1] >= 16 && b[1] <= 31 || b[0] == 192 && b[1] == 168
}
func (g *Guard) IsAllowedOriginFor(origin, requestHost string) bool {
	if g.allowWailsNativeOrigin && origin == "wails://wails" || unconditionalOrigin(origin) {
		return true
	}
	if requestHost == "" {
		return false
	}
	rest, ok := httpOriginRest(origin)
	if !ok {
		return false
	}
	host := HostOf(rest)
	return host == requestHost && (privateLANHost(host) || TailscaleNameAllowed(host, g.extra))
}

const corsVary = "origin, access-control-request-method, access-control-request-headers"
const corsMethods = "GET,POST,PUT,PATCH,DELETE,OPTIONS"
const corsHeaders = "authorization,content-type,x-otto-ui-conn,if-none-match,traceparent"
const corsExposed = "etag,traceparent,x-otto-route"

// The additive verified-download mode exposes its ordinary response proof.
// Source route exposure stays byte-for-byte unchanged everywhere else.
func exposedResponseHeaders(r *http.Request) string {
	if r.Method == http.MethodPost && r.URL.Query().Get("download_completion") == "fixed-length" {
		segments := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/")
		if len(segments) == 7 && segments[0] == "api" && segments[1] == "v1" && segments[2] == "connections" && segments[3] != "" && segments[4] == "db" && segments[5] == "transfers" && segments[6] == "export" {
			return corsExposed + ",content-disposition,x-otto-artifact-completion"
		}
	}
	return corsExposed
}

// CORS must wrap Host guard middleware, matching source layer order. All
// OPTIONS requests are answered before routing, even without a valid origin;
// denied origins simply receive no Access-Control-Allow-Origin grant.
func (g *Guard) CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers := make(http.Header)
		headers.Add("Vary", corsVary)
		origin := r.Header.Get("Origin")
		host := ""
		if raw, present := requestHost(r); present && visibleHeader(raw) {
			host = HostOf(raw)
		}
		if origin != "" && visibleHeader(origin) && g.IsAllowedOriginFor(origin, host) {
			headers.Set("Access-Control-Allow-Origin", origin)
		}
		if r.Method == http.MethodOptions {
			headers.Set("Access-Control-Allow-Methods", corsMethods)
			headers.Set("Access-Control-Allow-Headers", corsHeaders)
			headers.Set("Access-Control-Max-Age", "600")
			mergeCORSHeaders(w.Header(), headers)
			w.WriteHeader(http.StatusOK)
			return
		}
		headers.Set("Access-Control-Expose-Headers", exposedResponseHeaders(r))
		writer := &corsWriter{ResponseWriter: w, headers: headers}
		next.ServeHTTP(writer, r)
		if !writer.wrote {
			mergeCORSHeaders(w.Header(), headers)
		}
	})
}
func mergeCORSHeaders(dst, src http.Header) {
	for name, values := range src {
		if name != "Vary" {
			dst.Del(name)
		}
		for _, value := range values {
			dst.Add(name, value)
		}
	}
}

type corsWriter struct {
	http.ResponseWriter
	headers http.Header
	wrote   bool
}

func (w *corsWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// CORSUpgradeHeaders supplies only the outer layer's selected response fields
// to a protocol upgrader which writes directly to a hijacked connection. Tower
// applies these fields to 101 responses too; ordinary Header() reflection would
// also forward unrelated or handshake-owned fields. Return a fresh snapshot and
// retain existing Vary values before the layer's appended Vary value.
func (w *corsWriter) CORSUpgradeHeaders() http.Header {
	headers := w.headers.Clone()
	prior := append([]string(nil), w.Header().Values("Vary")...)
	headers["Vary"] = append(prior, headers.Values("Vary")...)
	return headers
}

func (w *corsWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	if code >= 100 && code < 200 && code != 101 {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	mergeCORSHeaders(w.Header(), w.headers)
	w.wrote = true
	w.ResponseWriter.WriteHeader(code)
}
func (w *corsWriter) Write(body []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}
func (w *corsWriter) Flush() {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}
func (w *corsWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("hijacking not supported")
	}
	return hijacker.Hijack()
}
func (w *corsWriter) Push(target string, opts *http.PushOptions) error {
	if pusher, ok := w.ResponseWriter.(http.Pusher); ok {
		return pusher.Push(target, opts)
	}
	return http.ErrNotSupported
}
