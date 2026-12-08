package spa

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func directiveSources(policy string) map[string][]string {
	out := map[string][]string{}
	for _, part := range strings.Split(policy, ";") {
		fields := strings.Fields(part)
		if len(fields) > 0 {
			out[fields[0]] = fields[1:]
		}
	}
	return out
}

func TestNativeCSPUsesOnlyOwnedDaemonAndMatchingWebsocket(t *testing.T) {
	for _, tc := range []struct{ origin, http, ws string }{
		{"http://127.0.0.1:17700", "http://127.0.0.1:17700", "ws://127.0.0.1:17700"},
		{"https://api.example.test:19453", "https://api.example.test:19453", "wss://api.example.test:19453"},
		{"http://EXAMPLE.COM:80", "http://example.com", "ws://example.com"},
		{"http://[::1]:19453", "http://[::1]:19453", "ws://[::1]:19453"},
		{"http://100.64.0.2:7777", "http://100.64.0.2:7777", "ws://100.64.0.2:7777"},
		{"https://bücher.example", "https://xn--bcher-kva.example", "wss://xn--bcher-kva.example"},
	} {
		t.Run(tc.origin, func(t *testing.T) {
			policy, err := NativeCSP(tc.origin)
			if err != nil {
				t.Fatal(err)
			}
			got := directiveSources(policy)
			if want := []string{"'self'", tc.http, tc.ws, "blob:", "data:"}; !reflect.DeepEqual(got["connect-src"], want) {
				t.Fatalf("connect-src=%v want %v", got["connect-src"], want)
			}
			if want := []string{"'self'", "data:", "blob:", "https:", tc.http}; !reflect.DeepEqual(got["img-src"], want) {
				t.Fatalf("img-src=%v want %v", got["img-src"], want)
			}
			source := directiveSources(CSP)
			delete(source, "connect-src")
			delete(source, "img-src")
			delete(got, "connect-src")
			delete(got, "img-src")
			if !reflect.DeepEqual(source, got) {
				t.Fatalf("unrelated source allowances changed: %v", got)
			}
			if strings.Contains(policy, ":7700") || strings.Contains(policy, "*") {
				t.Fatal("native policy broadened or retained unrelated source daemon", policy)
			}
		})
	}
}

func TestNativeCSPRejectsNonOriginsAndPolicyInjection(t *testing.T) {
	for _, origin := range []string{"", "http://", "wails://wails", "ftp://example.test", "https://user:synthetic@example.test", "http://example.test/", "http://example.test/path", "http://example.test?", "http://example.test?x=1", "http://example.test#", "http://example.test/#frag", "http://example.test:", "http://example.test:65536", "http://[fe80::1%25en0]:17700", "http://example.test;script-src", "http://*.example.test", "http://example.test'", "http://example.test\r\nconnect-src:*", " http://example.test", "http://example.test "} {
		t.Run(origin, func(t *testing.T) {
			if policy, err := NativeCSP(origin); err == nil || policy != "" {
				t.Fatalf("invalid origin accepted: %q policy=%q err=%v", origin, policy, err)
			}
			if handler, err := NewNative(fixture, origin); err == nil || handler != nil {
				t.Fatal("native handler accepted invalid origin")
			}
		})
	}
}

func TestNewNativePreservesAssetsFallbackAndHTTPPolicy(t *testing.T) {
	native, err := NewNative(fixture, "http://127.0.0.1:19453")
	if err != nil {
		t.Fatal(err)
	}
	policy, _ := NativeCSP("http://127.0.0.1:19453")
	for _, path := range []string{"/", "/index.html", "/git/repo", "/assets/main.js", "/assets/gone-AbCdEfGh.js", "/api/v1/missing", "/ws/missing"} {
		a, b := httptest.NewRecorder(), httptest.NewRecorder()
		request := httptest.NewRequest("GET", path, nil)
		New(fixture).ServeHTTP(a, request)
		native.ServeHTTP(b, request)
		if a.Code != b.Code || a.Body.String() != b.Body.String() {
			t.Fatalf("%s native changed response: %d %q vs %d %q", path, b.Code, b.Body, a.Code, a.Body)
		}
		if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/ws/") {
			if b.Header().Get("Content-Security-Policy") != "" {
				t.Fatal("reserved route acquired native policy")
			}
			continue
		}
		if a.Header().Get("Content-Security-Policy") != CSP || b.Header().Get("Content-Security-Policy") != policy {
			t.Fatal("HTTP/native policy selection failed")
		}
		a.Header().Del("Content-Security-Policy")
		b.Header().Del("Content-Security-Policy")
		if !reflect.DeepEqual(a.Header(), b.Header()) {
			t.Fatalf("%s other headers changed", path)
		}
	}
}
