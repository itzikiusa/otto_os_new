package netguard

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestBlockedAddresses(t *testing.T) {
	blocked := []string{"127.0.0.1", "10.0.0.5", "192.168.1.1", "172.16.0.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "0.1.2.3", "198.18.0.1", "198.19.255.254", "192.0.0.8", "240.0.0.1", "255.255.255.255", "224.0.0.1", "192.0.2.1", "198.51.100.1", "203.0.113.1", "::ffff:127.0.0.1", "::1", "::", "64:ff9b::a9fe:a9fe", "64:ff9b::7f00:1", "64:ff9b:1::1", "2002:7f00:1::", "2002:a9fe:a9fe::1", "2002:c0a8:101::", "::127.0.0.1", "::a9fe:a9fe", "2001:0:1:2:3:4:80ff:fffe", "fec0::1", "fe80::1", "fd00::1", "2001:db8::1", "ff02::1"}
	for _, ip := range blocked {
		if !IsBlockedIP(netip.MustParseAddr(ip)) {
			t.Errorf("%s must be blocked", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "1.1.1.1", "198.20.0.1", "64:ff9b::808:808", "2002:808:808::1", "2606:4700:4700::1111", "::ffff:8.8.8.8", "100.63.255.255", "100.128.0.0", "192.0.1.1"} {
		if IsBlockedIP(netip.MustParseAddr(ip)) {
			t.Errorf("%s must be allowed", ip)
		}
	}
}

func directProxy(*http.Request) (*url.URL, error) { return nil, nil }

type resolverFunc func(context.Context, string, string) ([]netip.Addr, error)

func (f resolverFunc) LookupNetIP(c context.Context, n, h string) ([]netip.Addr, error) {
	return f(c, n, h)
}
func guardWith(ips ...string) *Guard {
	return &Guard{Proxy: directProxy, Resolver: resolverFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		var out []netip.Addr
		for _, ip := range ips {
			out = append(out, netip.MustParseAddr(ip))
		}
		return out, nil
	})}
}

func TestCheckURLAndIPv6Literals(t *testing.T) {
	g := &Guard{Proxy: directProxy, Resolver: resolverFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		t.Fatal("literal must not use DNS")
		return nil, nil
	})}
	for _, raw := range []string{"http://127.0.0.1/", "http://169.254.169.254/latest/meta-data/", "http://[::1]/", "http://[::ffff:169.254.169.254]/", "http://[64:ff9b::a9fe:a9fe]:8080/", "http://2130706433/", "http://0x7f000001/", "http://0177.0.0.1/", "http://127.1/", "http://2852039166/"} {
		if err := g.CheckURL(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "blocked address") {
			t.Errorf("%s: %v", raw, err)
		}
	}
	for _, raw := range []string{"file:///etc/passwd", "data:text/plain,hi", "https://", "http://[bad]/", "nonsense"} {
		if g.CheckURL(context.Background(), raw) == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, raw := range []string{"http://8.8.8.8/", "http://[2606:4700:4700::1111]/"} {
		if err := g.CheckURL(context.Background(), raw); err != nil {
			t.Error(err)
		}
	}
}

func TestResolveCheckedPorts(t *testing.T) {
	for _, tc := range []struct {
		raw, host string
		port      uint16
	}{{"https://[2606:4700:4700::1111]/x", "2606:4700:4700::1111", 443}, {"grpc://8.8.8.8:50051", "8.8.8.8", 50051}, {"grpcs://8.8.8.8", "8.8.8.8", 80}, {"wss://8.8.8.8", "8.8.8.8", 443}} {
		host, addrs, err := (&Guard{}).ResolveChecked(context.Background(), tc.raw)
		if err != nil || host != tc.host || len(addrs) != 1 || addrs[0].Port() != tc.port {
			t.Errorf("%s: %s %v %v", tc.raw, host, addrs, err)
		}
	}
}
func TestResolverRejectsAnyBlockedEmptyOrFailure(t *testing.T) {
	for _, g := range []*Guard{guardWith("127.0.0.1"), guardWith("8.8.8.8", "10.0.0.1"), guardWith(), {Resolver: resolverFunc(func(context.Context, string, string) ([]netip.Addr, error) { return nil, errors.New("offline") })}} {
		if _, err := g.ResolveHostChecked(context.Background(), "localhost", 80); err == nil {
			t.Fatal("accepted untrusted DNS")
		}
	}
}
func TestLiteralCheck(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1/", "http://[::1]:7700/", "http://169.254.169.254/", "ftp://example.com/", "file:///etc/passwd"} {
		u, _ := url.Parse(raw)
		if CheckURLLiteral(u) {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, raw := range []string{"https://example.com/", "https://8.8.8.8/"} {
		u, _ := url.Parse(raw)
		if !CheckURLLiteral(u) {
			t.Errorf("blocked %s", raw)
		}
	}
}
func TestExplicitLocalTargets(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:3845/mcp", "http://localhost:8080/", "http://LOCALHOST/", "http://[::1]:9000/mcp", "http://10.0.0.5/", "https://192.168.1.20:8443/", "http://172.16.4.4/", "http://100.101.102.103/", "http://[fd00::1]/", "http://[::ffff:127.0.0.1]/", "http://2130706433/"} {
		u, _ := url.Parse(raw)
		if !IsExplicitLocalTarget(u) {
			t.Errorf("not local: %s", raw)
		}
	}
	for _, raw := range []string{"http://169.254.169.254/latest/meta-data/", "http://[fe80::1]/", "http://0.0.0.0/", "http://224.0.0.1/", "http://255.255.255.255/", "https://example.com/", "https://8.8.8.8/", "http://internal.corp/", "http://localhost.evil.example/", "file:///etc/passwd", "http://[::ffff:100.64.0.1]/", "http://[fec0::1]/", "http://[64:ff9b::7f00:1]/"} {
		u, _ := url.Parse(raw)
		if IsExplicitLocalTarget(u) {
			t.Errorf("unexpected local: %s", raw)
		}
	}
}
func TestTLSOrLoopback(t *testing.T) {
	for _, raw := range []string{"https://site.atlassian.net", "http://localhost:8081", "http://127.0.0.1:8081/api", "http://[::1]:8081", "ws://localhost/", "grpc://127.0.0.2/", "wss://example.com", "grpcs://example.com", "http://2130706433/"} {
		if err := RequireTLSOrLoopback(raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	for _, raw := range []string{"http://registry.internal:8081", "http://10.0.0.5", "file:///etc/passwd", "http://[::ffff:127.0.0.1]/", "http://localhost./"} {
		if RequireTLSOrLoopback(raw) == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

// The injected dialer sees only vetted numeric addresses. A DNS answer changing
// between preflight and connect is rejected before a dial occurs.
func TestDialPinningAndRebinding(t *testing.T) {
	calls := 0
	dialed := ""
	g := &Guard{Proxy: directProxy, Resolver: resolverFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		calls++
		if calls == 1 {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}), DialContext: func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("blocked rebind dialed")
		return nil, nil
	}}
	if err := g.CheckURL(context.Background(), "http://public.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.NewClient().Get("http://public.example"); err == nil {
		t.Fatal("rebind accepted")
	}
	g = guardWith("8.8.8.8")
	g.DialContext = func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed = addr
		return nil, errors.New("expected dial stop")
	}
	g.NewClient().Get("http://public.example:8080")
	if dialed != "8.8.8.8:8080" {
		t.Fatalf("dial was not pinned: %s", dialed)
	}
}
func TestHTTPRedirects(t *testing.T) {
	for _, tc := range []struct {
		name, location string
		wantStatus     int
		wantErr        bool
	}{{"literal blocked", "http://127.0.0.1/private", 302, false}, {"metadata blocked", "http://169.254.169.254/latest", 302, false}, {"scheme blocked", "ftp://public.example/", 302, false}, {"DNS blocked", "http://internal.example/", 0, true}, {"limit", "/again", 302, true}} {
		t.Run(tc.name, func(t *testing.T) {
			dials := 0
			g := &Guard{Proxy: directProxy, Resolver: resolverFunc(func(_ context.Context, _, h string) ([]netip.Addr, error) {
				if h == "internal.example" {
					return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
				}
				return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
			}), DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
				if addr != "8.8.8.8:80" {
					t.Errorf("unsafe dial %s", addr)
				}
				dials++
				a, b := net.Pipe()
				go func() {
					defer b.Close()
					req, err := http.ReadRequest(bufio.NewReader(b))
					if err != nil {
						return
					}
					io.Copy(io.Discard, req.Body)
					fmt.Fprintf(b, "HTTP/1.1 302 Found\r\nLocation: %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", tc.location)
				}()
				return a, nil
			}}
			resp, err := g.NewClient().Get("http://public.example/")
			if (err != nil) != tc.wantErr {
				t.Fatalf("response %v err %v", resp, err)
			}
			if resp != nil {
				resp.Body.Close()
				if resp.StatusCode != tc.wantStatus {
					t.Fatal(resp.StatusCode)
				}
			}
			if tc.name == "limit" && (err == nil || !strings.Contains(err.Error(), "too many redirects")) {
				t.Fatalf("redirect limit error: %v", err)
			}
			if tc.name == "limit" && dials != MaxRedirects {
				t.Fatalf("dials %d want %d", dials, MaxRedirects)
			}
			if tc.name != "limit" && dials != 1 {
				t.Fatalf("unexpected dials %d", dials)
			}
		})
	}
}
func TestBlockingRedirectPolicy(t *testing.T) {
	g := guardWith("10.0.0.1")
	u, _ := url.Parse("http://private.example/")
	err := g.RedirectPolicy()(&http.Request{URL: u}, []*http.Request{{}})
	if !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("%v", err)
	}
}
func TestResolutionUsesContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g := &Guard{Proxy: directProxy, Resolver: resolverFunc(func(ctx context.Context, _, _ string) ([]netip.Addr, error) { return nil, ctx.Err() })}
	if _, err := g.ResolveHostChecked(ctx, "public.example", 80); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

// Source reqwest allows a proxy configured by numeric IP (hyper does not invoke
// its resolver for literals), while a proxy hostname uses GuardedResolver.
func TestConfiguredProxyLiteralAndHostnameParity(t *testing.T) {
	for _, tc := range []struct {
		name, proxy string
		blocked     bool
	}{
		{"numeric-loopback", "http://127.0.0.1:9000", false},
		{"hostname-loopback", "http://proxy.internal:9000", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy, _ := url.Parse(tc.proxy)
			dials := 0
			lookups := 0
			g := &Guard{Proxy: http.ProxyURL(proxy), Resolver: resolverFunc(func(_ context.Context, _, host string) ([]netip.Addr, error) {
				lookups++
				if host != "proxy.internal" {
					t.Errorf("unexpected DNS %s", host)
				}
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			}), DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
				dials++
				if address != "127.0.0.1:9000" {
					t.Errorf("proxy dial %s", address)
				}
				a, b := net.Pipe()
				go func() {
					defer b.Close()
					req, err := http.ReadRequest(bufio.NewReader(b))
					if err != nil {
						return
					}
					if req.RequestURI != "http://public.example/path" {
						t.Errorf("proxy request target %s", req.RequestURI)
					}
					fmt.Fprint(b, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
				}()
				return a, nil
			}}
			resp, err := g.NewClient().Get("http://public.example/path")
			if tc.blocked {
				if err == nil || dials != 0 || lookups != 1 {
					t.Fatalf("hostname proxy guard err=%v dials=%d lookups=%d", err, dials, lookups)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				body, _ := io.ReadAll(resp.Body)
				if string(body) != "ok" || dials != 1 || lookups != 0 {
					t.Fatalf("literal proxy body=%q dials=%d lookups=%d", body, dials, lookups)
				}
			}
		})
	}
}

func TestCredentialGateRejectsMalformedTLSURL(t *testing.T) {
	for _, raw := range []string{"https://", "wss://", "https://example.com:65536/"} {
		if err := RequireTLSOrLoopback(raw); err == nil {
			t.Errorf("accepted malformed credential URL %s", raw)
		}
	}
}

func TestEnvironmentProxyMatchesSource(t *testing.T) {
	cases := []struct {
		name, raw, want string
		env             map[string]string
	}{
		{"all fallback", "http://example.com/", "http://127.0.0.1:9000", map[string]string{"ALL_PROXY": "http://127.0.0.1:9000"}},
		{"https specific", "https://example.com/", "http://specific:80", map[string]string{"ALL_PROXY": "http://fallback:80", "HTTPS_PROXY": "http://specific:80"}},
		{"uppercase empty suppresses lowercase", "http://example.com/", "", map[string]string{"HTTP_PROXY": "", "http_proxy": "http://ignored:80"}},
		{"no implicit localhost bypass", "http://localhost/", "http://proxy:80", map[string]string{"HTTP_PROXY": "http://proxy:80"}},
		{"CGI disables all proxies", "https://example.com/", "", map[string]string{"REQUEST_METHOD": "GET", "ALL_PROXY": "http://proxy:80"}},
		{"domain no proxy", "http://deep.example.com/", "", map[string]string{"ALL_PROXY": "http://proxy:80", "NO_PROXY": ".example.com"}},
		{"CIDR no proxy", "http://10.1.2.3/", "", map[string]string{"ALL_PROXY": "http://proxy:80", "NO_PROXY": "10.0.0.0/8"}},
		{"wildcard hostname", "http://example.com/", "", map[string]string{"ALL_PROXY": "http://proxy:80", "NO_PROXY": "*"}},
		{"wildcard does not match numeric source", "http://8.8.8.8/", "http://proxy:80", map[string]string{"ALL_PROXY": "http://proxy:80", "NO_PROXY": "*"}},
		{"invalid specific falls back", "http://example.com/", "http://fallback:80", map[string]string{"HTTP_PROXY": "ftp://ignored:80", "ALL_PROXY": "http://fallback:80"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			selector := EnvironmentProxy(func(k string) (string, bool) { v, ok := tc.env[k]; return v, ok })
			req, _ := http.NewRequest("GET", tc.raw, nil)
			proxy, err := selector(req)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if proxy != nil {
				got = proxy.String()
			}
			if got != tc.want {
				t.Errorf("proxy=%q want %q", got, tc.want)
			}
		})
	}
}
