package hostguard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

type settingsFunc func(context.Context, string) (any, bool, error)

func (f settingsFunc) GetSetting(c context.Context, k string) (any, bool, error) { return f(c, k) }
func fixtureOptions() Options {
	return Options{LookupEnv: func(string) string { return "" }, LocalHostname: func(context.Context) (string, error) { return "My-Mac", nil }}
}
func fixtureGuard() *Guard { return New(fixtureOptions()) }
func str(s string) *string { return &s }
func TestHostParsingStripsPortAndCase(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{{"LocalHost:7700", "localhost"}, {"[::1]:7700", "[::1]"}, {"mac.tail1234.ts.net.", "mac.tail1234.ts.net"}, {"192.168.1.5", "192.168.1.5"}, {" LOCALHOST...: ", "localhost"}, {"localhost:", "localhost"}, {"[::1]anything", "[::1]"}} {
		if got := HostOf(tc.raw); got != tc.want {
			t.Errorf("%q got %q want %q", tc.raw, got, tc.want)
		}
	}
}
func TestOnlyOwnMDNSNamesAreTrusted(t *testing.T) {
	own := []string{"otto.local", "my-mac.local"}
	for _, host := range own {
		if !HostAllowedIn(host, nil, own) {
			t.Error(host)
		}
	}
	for _, host := range []string{"evil.local", "other-mac.local", "local"} {
		if HostAllowedIn(host, nil, own) {
			t.Errorf("trusted %s", host)
		}
	}
	g := fixtureGuard()
	if !g.HostAllowed("otto.local") || !g.HostAllowed("my-mac.local") || g.HostAllowed("evil-rebind.local") {
		t.Fatal("own mDNS policy")
	}
}
func TestRebindingNamesAndLiteralFreedom(t *testing.T) {
	g := fixtureGuard()
	for _, host := range []string{"127.0.0.1", "localhost", "tauri.localhost", "[::1]", "192.168.1.20", "100.101.102.103", "[fd7a:115c:a1e0::1]", "otto.local", "my-mac.local", "my-mac.tail1234.ts.net", "8.8.8.8", "169.254.169.254", "0.0.0.0", "[::]", "[ff02::1]"} {
		if !g.HostAllowed(host) {
			t.Errorf("source allows %s", host)
		}
	}
	for _, host := range []string{"evil.example", "127.0.0.1.nip.io", "localhost.evil.example", "ts.net.evil", "[fe80::1%en0]"} {
		if g.HostAllowed(host) {
			t.Errorf("trusted %s", host)
		}
	}
}
func TestConfiguredHostsPinTailscale(t *testing.T) {
	extra := ParseHostList(" Otto.Example.com , my-mac.tail1234.ts.net. ,,")
	if !HostAllowedIn("otto.example.com", extra, nil) || !TailscaleNameAllowed("my-mac.tail1234.ts.net", extra) || TailscaleNameAllowed("other.tail9999.ts.net", extra) {
		t.Fatal(extra)
	}
	if !TailscaleNameAllowed("other.tail9999.ts.net", nil) {
		t.Fatal("unconfigured tailnet names must work")
	}
}
func TestClientIPTrustComesFromSetting(t *testing.T) {
	d := ParseClientIPTrust(nil)
	if d.HeaderFor("otto.example.com", str("otto.example.com")) != "cf-connecting-ip" || d.HeaderFor("my-mac.tail1.ts.net", str("otto.example.com")) != "" || d.HeaderFor("my-mac.tail1.ts.net", str("my-mac.tail1.ts.net")) != "" {
		t.Fatal("default trust")
	}
	for _, off := range []string{"", "none", "OFF", "bad header\n"} {
		if ParseClientIPTrust(&off).HeaderFor("otto.example.com", str("otto.example.com")) != "" {
			t.Errorf("trusted %q", off)
		}
	}
	h := ParseClientIPTrust(str("CF-Connecting-IP"))
	if h.HeaderFor("other.example.org", nil) != "cf-connecting-ip" {
		t.Fatal("explicit trust should apply to every allowed tunnel DNS host")
	}
}
func TestStaticMiddleware(t *testing.T) {
	g := fixtureGuard()
	handler := g.StaticMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	for _, tc := range []struct {
		host   string
		status int
	}{{"evil.example:7700", 421}, {"127.0.0.1:7700", 200}, {"localhost:5173", 200}, {"", 200}, {"\xff.example", 421}} {
		r := httptest.NewRequest("GET", "/meta", nil)
		r.Host = tc.host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%q status%d", tc.host, w.Code)
		}
		if tc.status == 421 && (!strings.Contains(w.Body.String(), `"code":"bad_host"`) || !strings.Contains(w.Body.String(), "share_base_url")) {
			t.Fatal(w.Body.String())
		}
	}
}
func TestSettingsCacheAndLoopbackHotPath(t *testing.T) {
	now := time.Unix(100, 0)
	calls := 0
	settings := map[string]any{"share_base_url": " https://Tunnel.Example/ ", "trusted_client_ip_header": "X-Real-IP"}
	opts := fixtureOptions()
	opts.Now = func() time.Time { return now }
	opts.Settings = settingsFunc(func(_ context.Context, k string) (any, bool, error) { calls++; v, ok := settings[k]; return v, ok, nil })
	g := New(opts)
	handler := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	request := func(host string) int {
		r := httptest.NewRequest("GET", "/meta?keep=one&keep=two", nil)
		r.Host = host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	for _, host := range []string{"localhost:7700", "127.0.0.2", "[::1]", "192.168.1.20", ""} {
		if request(host) != 204 {
			t.Fatal(host)
		}
	}
	if calls != 0 {
		t.Fatal("hot path queried settings")
	}
	if request("tunnel.example") != 204 || calls != 2 {
		t.Fatalf("first settings load calls%d", calls)
	}
	settings["share_base_url"] = "https://new.example/"
	now = now.Add(15*time.Second - time.Nanosecond)
	if request("tunnel.example") != 204 || calls != 2 {
		t.Fatal("cache expired early")
	}
	now = now.Add(time.Nanosecond)
	if request("new.example") != 204 || calls != 4 {
		t.Fatalf("cache did not expire at15s calls%d", calls)
	}
	if request("tunnel.example") != 421 {
		t.Fatal("old share host still allowed")
	}
}
func TestSettingsFailuresFailClosedWithoutRestrictingStaticHosts(t *testing.T) {
	opts := fixtureOptions()
	opts.LookupEnv = func(string) string { return "custom.example" }
	opts.Settings = settingsFunc(func(context.Context, string) (any, bool, error) { return nil, false, errors.New("offline") })
	g := New(opts)
	var stamped ClientIP
	handler := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stamped, _ = ClientIPFromContext(r.Context())
		w.WriteHeader(204)
	}))
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "custom.example"
	r.RemoteAddr = "127.0.0.1:6000"
	r.Header.Set("CF-Connecting-IP", "8.8.8.8")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 204 || stamped.IP != netip.MustParseAddr("127.0.0.1") || stamped.Local {
		t.Fatalf("status%d stamped%+v", w.Code, stamped)
	}
}
func TestClientIPStampingAndRequestPreservation(t *testing.T) {
	for _, tc := range []struct {
		name, host, peer, trust, forward, want string
		hasTrust, local                        bool
	}{{"defaultShare", "tunnel.example", "127.0.0.1:6000", "", "8.8.8.8, 1.1.1.1", "1.1.1.1", false, false}, {"explicitAnyAllowed", "my-mac.tail.ts.net", "[::1]:6000", "X-Forwarded-For", "8.8.8.8, 1.1.1.1", "1.1.1.1", true, false}, {"funnelNeverDefault", "my-mac.tail.ts.net", "127.0.0.1:6000", "", "8.8.8.8", "127.0.0.1", false, false}, {"nonloopPeer", "tunnel.example", "192.168.1.3:6000", "CF-Connecting-IP", "8.8.8.8", "192.168.1.3", true, false}, {"localDesktop", "localhost:7700", "127.0.0.1:6000", "CF-Connecting-IP", "8.8.8.8", "127.0.0.1", true, true}, {"noncanonicalIPv6Host", "[0:0:0:0:0:0:0:1]", "[::1]:6000", "", "", "::1", false, false}, {"missingHost", "", "127.0.0.1:6000", "", "", "127.0.0.1", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			opts := fixtureOptions()
			opts.Settings = settingsFunc(func(_ context.Context, k string) (any, bool, error) {
				if k == "share_base_url" {
					return "https://tunnel.example", true, nil
				}
				return tc.trust, tc.hasTrust, nil
			})
			g := New(opts)
			called := false
			handler := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				ip, ok := ClientIPFromContext(r.Context())
				if !ok || ip.IP != netip.MustParseAddr(tc.want) || ip.Local != tc.local {
					t.Errorf("clientIP%+v present%v", ip, ok)
				}
				if r.URL.RawQuery != "token=keep&token=two" || r.Header.Get("X-Keep") != "unchanged" {
					t.Error("guard changed request query/headers")
				}
			}))
			r := httptest.NewRequest("GET", "/meta?token=keep&token=two", nil)
			r.Host = tc.host
			r.RemoteAddr = tc.peer
			r.Header.Set("CF-Connecting-IP", tc.forward)
			r.Header.Set("X-Forwarded-For", tc.forward)
			r.Header.Set("X-Keep", "unchanged")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if !called {
				t.Fatalf("rejected status%d", w.Code)
			}
		})
	}
}
func TestNoPeerMeansNoClientIPStamp(t *testing.T) {
	g := fixtureGuard()
	handler := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := ClientIPFromContext(r.Context()); ok {
			t.Error("invented peer IP")
		}
	}))
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "localhost"
	r.RemoteAddr = ""
	handler.ServeHTTP(httptest.NewRecorder(), r)
}
func TestOwnMDNSAndEnvironmentAreReadOnce(t *testing.T) {
	var mu sync.Mutex
	envCalls, probeCalls := 0, 0
	opts := fixtureOptions()
	opts.LookupEnv = func(string) string { mu.Lock(); defer mu.Unlock(); envCalls++; return "custom.example" }
	opts.LocalHostname = func(context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		probeCalls++
		return "My-Mac", nil
	}
	g := New(opts)
	for i := 0; i < 5; i++ {
		if !g.HostAllowed("my-mac.local") || !g.HostAllowed("custom.example") {
			t.Fatal("configured names lost")
		}
	}
	if envCalls != 1 || probeCalls != 1 {
		t.Fatalf("env%d probe%d", envCalls, probeCalls)
	}
}

func TestPeerSocketScopeIsNotPartOfClientIP(t *testing.T) {
	g := fixtureGuard()
	handler := g.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, ok := ClientIPFromContext(r.Context())
		if !ok || ip.IP != netip.MustParseAddr("fe80::1") {
			t.Errorf("socket scope leaked into IP value: %+v", ip)
		}
	}))
	r := httptest.NewRequest("GET", "/meta", nil)
	r.Host = "localhost"
	r.RemoteAddr = "[fe80::1%en0]:1234"
	handler.ServeHTTP(httptest.NewRecorder(), r)
}
