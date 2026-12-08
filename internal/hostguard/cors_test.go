package hostguard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOriginTrustExactSourceRules(t *testing.T) {
	g := fixtureGuard()
	for _, origin := range []string{"tauri://localhost", "http://tauri.localhost", "http://localhost:5173", "https://127.0.0.1:7700", "http://[::1]:9000", "https://sub.localhost:8080"} {
		if !g.IsAllowedOriginFor(origin, "") {
			t.Errorf("denied desktop origin%s", origin)
		}
	}
	for _, origin := range []string{"https://evil.example", "http://127.0.0.2", "http://LOCALHOST:5173", "HTTP://localhost:5173", "http://localhost.:5173", "null", "ws://localhost", "http://169.254.169.254", "http://[fd00::1]"} {
		if g.IsAllowedOriginFor(origin, "") {
			t.Errorf("granted foreign origin%s", origin)
		}
	}
	for _, tc := range []struct {
		origin, host string
		want         bool
	}{{"https://192.168.1.20:5173", "192.168.1.20", true}, {"http://192.168.1.1", "192.168.1.20", false}, {"http://10.1.2.3:5173", "10.1.2.3", true}, {"http://172.31.255.1", "172.31.255.1", true}, {"http://172.32.0.1", "172.32.0.1", false}, {"https://mac.tail.ts.net:5173", "mac.tail.ts.net", true}, {"https://other.tail.ts.net", "mac.tail.ts.net", false}, {"http://100.101.102.103", "100.101.102.103", false}, {"https://tunnel.example", "tunnel.example", false}, {"http://[fd00::1]", "[fd00::1]", false}} {
		if got := g.IsAllowedOriginFor(tc.origin, tc.host); got != tc.want {
			t.Errorf("origin%s host%s got%v", tc.origin, tc.host, got)
		}
	}
}
func TestTailscaleOriginHonorsPin(t *testing.T) {
	opts := fixtureOptions()
	opts.LookupEnv = func(string) string { return "one.tail.ts.net" }
	g := New(opts)
	if !g.IsAllowedOriginFor("https://one.tail.ts.net:5173", "one.tail.ts.net") || g.IsAllowedOriginFor("https://other.tail.ts.net", "other.tail.ts.net") {
		t.Fatal("origin tailscale pin ignored")
	}
}
func TestCORSPreflightHeadersAndCache(t *testing.T) {
	g := fixtureGuard()
	called := false
	handler := g.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(204) }))
	for _, tc := range []struct {
		origin, host string
		allowed      bool
	}{{"tauri://localhost", "", true}, {"https://192.168.1.20:5173", "192.168.1.20:7443", true}, {"http://192.168.1.1", "192.168.1.20:7443", false}, {"https://evil.example", "", false}, {"", "", false}} {
		r := httptest.NewRequest("OPTIONS", "/api/v1/health", nil)
		r.Host = tc.host
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		r.Header.Set("Access-Control-Request-Method", "GET")
		r.Header.Set("Access-Control-Request-Headers", "authorization")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 200 || called {
			t.Fatal("preflight reached router")
		}
		want := ""
		if tc.allowed {
			want = tc.origin
		}
		if w.Header().Get("Access-Control-Allow-Origin") != want {
			t.Fatal(w.Header())
		}
		if w.Header().Get("Access-Control-Max-Age") != "600" {
			t.Fatal("source static preflight max-age applies even denied origins")
		}
		if w.Header().Get("Access-Control-Allow-Methods") != "GET,POST,PUT,PATCH,DELETE,OPTIONS" || w.Header().Get("Access-Control-Allow-Headers") != "authorization,content-type,x-otto-ui-conn,if-none-match,traceparent" {
			t.Fatal(w.Header())
		}
		if w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatal("unexpected cookie credentials")
		}
		if w.Header().Get("Access-Control-Expose-Headers") != "" {
			t.Fatal("exposed response headers on preflight")
		}
	}
}
func TestCORSRegularResponseAndGuardOrdering(t *testing.T) {
	g := fixtureGuard()
	handler := g.CORS(g.StaticMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		w.WriteHeader(204)
	})))
	r := httptest.NewRequest("GET", "/meta?token=preserve", nil)
	r.Host = "localhost"
	r.Header.Set("Origin", "tauri://localhost")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != "tauri://localhost" || w.Header().Get("Access-Control-Expose-Headers") != "etag,traceparent,x-otto-route" {
		t.Fatal(w.Header())
	}
	vary := strings.Join(w.Header().Values("Vary"), ",")
	if !strings.Contains(vary, "Accept-Encoding") || !strings.Contains(vary, "origin, access-control-request-method, access-control-request-headers") {
		t.Fatal(vary)
	}
	r = httptest.NewRequest("OPTIONS", "/meta", nil)
	r.Host = "evil.example"
	r.Header.Set("Origin", "tauri://localhost")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "tauri://localhost" {
		t.Fatal("source CORS outside hostguard must answer OPTIONS before host validation")
	}
}
