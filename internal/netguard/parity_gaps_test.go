package netguard

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Rust uses url::Url, whose special-scheme canonicalization is WHATWG rather
// than net/url. These inputs are accepted by the source parser, not stricter
// replacement policy. Opaque grpc hosts deliberately preserve their case.
func TestWHATWGParsingParity(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"http:example.com/a", "http://example.com/a"},
		{"https:///EXAMPLE.com:443/a/../b", "https://example.com/b"},
		{`http:\\example.com\path`, "http://example.com/path"},
		{"\t https://exam\nple.com/ \r\n", "https://example.com/"},
		{"http://%31%32%37.0.0.1/", "http://127.0.0.1/"},
		{"https://bücher.example/a", "https://xn--bcher-kva.example/a"},
		{"http://8.8.8.8:80/", "http://8.8.8.8/"},
		{"https://example.com/a/%2e%2e/b", "https://example.com/b"},
		{"grpc://EXAMPLE.com:80/a", "grpc://EXAMPLE.com:80/a"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			u, err := parseURL(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			if u.String() != tc.want {
				t.Errorf("canonical URL=%q want %q", u.String(), tc.want)
			}
		})
	}
}
func TestWHATWGPolicyClassificationParity(t *testing.T) {
	for _, raw := range []string{"http:127.0.0.1/", `http:\\127.0.0.1\private`, "http://%31%32%37.0.0.1/"} {
		if err := (&Guard{}).CheckURL(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "blocked address") {
			t.Errorf("%q: %v", raw, err)
		}
	}
	for _, raw := range []string{"http:localhost:8080/", `http:\\127.0.0.1\api`} {
		if err := RequireTLSOrLoopback(raw); err != nil {
			t.Errorf("credential local form %q: %v", raw, err)
		}
	}
	g := &Guard{Resolver: resolverFunc(func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "xn--bcher-kva.example" {
			t.Errorf("DNS host=%q", host)
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	})}
	if err := g.CheckURL(context.Background(), "https://bücher.example/"); err != nil {
		t.Fatal(err)
	}
}

// A real in-memory protocol peer checks the wire handshake and then serves an
// HTTP response through the established tunnel. No live DNS/proxy is involved.
func TestSOCKSProxyModes(t *testing.T) {
	for _, tc := range []struct {
		scheme      string
		local, auth bool
	}{
		{"socks4", true, false}, {"socks4a", false, false}, {"socks5", true, false}, {"socks5h", false, false}, {"socks5", true, true}, {"socks5h", false, true},
	} {
		t.Run(fmt.Sprintf("%s/auth=%v", tc.scheme, tc.auth), func(t *testing.T) {
			raw := tc.scheme + "://127.0.0.1:1080"
			if tc.auth {
				raw = tc.scheme + "://user:p%40ss@127.0.0.1:1080"
			}
			proxy, _ := url.Parse(raw)
			lookups := 0
			dials := 0
			finished := make(chan error, 1)
			g := &Guard{Proxy: http.ProxyURL(proxy), Resolver: resolverFunc(func(_ context.Context, _, host string) ([]netip.Addr, error) {
				lookups++
				if host != "public.example" {
					t.Errorf("unexpected DNS %q", host)
				}
				return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
			}), DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
				dials++
				if addr != "127.0.0.1:1080" {
					t.Errorf("proxy dial=%s", addr)
				}
				a, b := net.Pipe()
				go func() { defer b.Close(); finished <- serveSOCKSPeer(b, tc.scheme, tc.local, tc.auth) }()
				return a, nil
			}}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://public.example:8080/path", nil)
			resp, err := g.NewClient().Do(req)
			if err != nil {
				t.Fatalf("SOCKS exchange: %v", err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || string(body) != "ok" {
				t.Fatalf("body=%q err=%v", body, err)
			}
			if err := <-finished; err != nil {
				t.Fatal(err)
			}
			wantLookups := 0
			if tc.local {
				wantLookups = 1
			}
			if lookups != wantLookups || dials != 1 {
				t.Fatalf("DNS calls=%d want %d; dials=%d", lookups, wantLookups, dials)
			}
		})
	}
}
func serveSOCKSPeer(conn net.Conn, scheme string, local, auth bool) error {
	reader := bufio.NewReader(conn)
	var wireErr error
	if strings.HasPrefix(scheme, "socks4") {
		header := make([]byte, 8)
		if _, err := io.ReadFull(reader, header); err != nil {
			return err
		}
		user, err := reader.ReadString(0)
		if err != nil {
			return err
		}
		if header[0] != 4 || header[1] != 1 || binary.BigEndian.Uint16(header[2:4]) != 8080 || user != "\x00" {
			wireErr = fmt.Errorf("SOCKS4 header=%v user=%q", header, user)
		}
		if local {
			if string(header[4:8]) != string([]byte{8, 8, 8, 8}) {
				wireErr = fmt.Errorf("SOCKS4 local target=%v", header[4:8])
			}
		} else {
			if string(header[4:8]) != string([]byte{0, 0, 0, 255}) {
				wireErr = fmt.Errorf("SOCKS4a sentinel=%v", header[4:8])
			}
			domain, err := reader.ReadString(0)
			if err != nil {
				return err
			}
			if domain != "public.example\x00" {
				wireErr = fmt.Errorf("SOCKS4a domain=%q", domain)
			}
		}
		if _, err := conn.Write([]byte{0, 90, 0, 0, 0, 0, 0, 0}); err != nil {
			return err
		}
	} else {
		greeting := make([]byte, 2)
		if _, err := io.ReadFull(reader, greeting); err != nil {
			return err
		}
		methods := make([]byte, int(greeting[1]))
		if _, err := io.ReadFull(reader, methods); err != nil {
			return err
		}
		method := byte(0)
		if auth {
			method = 2
		}
		if greeting[0] != 5 || len(methods) != 1 || methods[0] != method {
			wireErr = fmt.Errorf("SOCKS5 methods=%v want only %d", methods, method)
		}
		if _, err := conn.Write([]byte{5, method}); err != nil {
			return err
		}
		if auth {
			header := make([]byte, 2)
			if _, err := io.ReadFull(reader, header); err != nil {
				return err
			}
			username := make([]byte, int(header[1]))
			if _, err := io.ReadFull(reader, username); err != nil {
				return err
			}
			n, err := reader.ReadByte()
			if err != nil {
				return err
			}
			password := make([]byte, int(n))
			if _, err := io.ReadFull(reader, password); err != nil {
				return err
			}
			if header[0] != 1 || string(username) != "user" || string(password) != "p@ss" {
				wireErr = fmt.Errorf("SOCKS5 authentication encoding mismatch")
			}
			if _, err := conn.Write([]byte{1, 0}); err != nil {
				return err
			}
		}
		request := make([]byte, 4)
		if _, err := io.ReadFull(reader, request); err != nil {
			return err
		}
		if request[0] != 5 || request[1] != 1 || request[2] != 0 {
			wireErr = fmt.Errorf("SOCKS5 request=%v", request)
		}
		var host string
		switch request[3] {
		case 1:
			b := make([]byte, 4)
			if _, err := io.ReadFull(reader, b); err != nil {
				return err
			}
			host = net.IP(b).String()
		case 3:
			n, err := reader.ReadByte()
			if err != nil {
				return err
			}
			b := make([]byte, int(n))
			if _, err := io.ReadFull(reader, b); err != nil {
				return err
			}
			host = string(b)
		case 4:
			b := make([]byte, 16)
			if _, err := io.ReadFull(reader, b); err != nil {
				return err
			}
			host = net.IP(b).String()
		default:
			return fmt.Errorf("invalid target address type %d", request[3])
		}
		port := make([]byte, 2)
		if _, err := io.ReadFull(reader, port); err != nil {
			return err
		}
		wantHost := "public.example"
		if local {
			wantHost = "8.8.8.8"
		}
		if host != wantHost || binary.BigEndian.Uint16(port) != 8080 {
			wireErr = fmt.Errorf("SOCKS5 target=%s:%d want %s:8080", host, binary.BigEndian.Uint16(port), wantHost)
		}
		if _, err := conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
			return err
		}
	}
	request, err := http.ReadRequest(reader)
	if err != nil {
		return err
	}
	if request.RequestURI != "/path" || request.Host != "public.example:8080" {
		wireErr = fmt.Errorf("tunnel HTTP authority/path mismatch")
	}
	_, err = fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
	if err != nil {
		return err
	}
	return wireErr
}
func TestSOCKSLocalResolutionRejectsMixedAnswersBeforeProxyDial(t *testing.T) {
	for _, scheme := range []string{"socks4", "socks5"} {
		t.Run(scheme, func(t *testing.T) {
			proxy, _ := url.Parse(scheme + "://127.0.0.1:1080")
			g := guardWith("8.8.8.8", "10.0.0.1")
			g.Proxy = http.ProxyURL(proxy)
			g.DialContext = func(context.Context, string, string) (net.Conn, error) {
				t.Error("blocked local DNS must stop before proxy connection")
				return nil, fmt.Errorf("unexpected dial")
			}
			if _, err := g.NewClient().Get("http://public.example/"); err == nil {
				t.Fatal("mixed local DNS answers accepted")
			}
		})
	}
}

func TestWHATWGRedirectBackslashAuthority(t *testing.T) {
	dials := 0
	g := guardWith("8.8.8.8")
	g.DialContext = func(_ context.Context, _, address string) (net.Conn, error) {
		dials++
		if address != "8.8.8.8:80" {
			t.Errorf("unexpected address %s", address)
		}
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			if _, err := http.ReadRequest(bufio.NewReader(b)); err != nil {
				return
			}
			fmt.Fprint(b, "HTTP/1.1 302 Found\r\nLocation: \\\\127.0.0.1\\private\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		}()
		return a, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://public.example/", nil)
	resp, err := g.NewClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 302 || dials != 1 {
		t.Fatalf("redirect response=%d dials=%d", resp.StatusCode, dials)
	}
	if resp.Header.Get("Location") != `\\127.0.0.1\private` {
		t.Fatalf("original Location header changed: %q", resp.Header.Get("Location"))
	}
}

// reqwest0.13.5 redirect.rs:239 strips these fields on any host, port, OR
// scheme change; unlike Go's default, child domains do not retain credentials.
func TestRedirectSensitiveHeadersSourcePolicy(t *testing.T) {
	for _, target := range []string{"https://child.example.com/", "https://example.com:8443/", "http://example.com/"} {
		t.Run(target, func(t *testing.T) {
			previous, _ := url.Parse("https://example.com/")
			next, _ := url.Parse(target)
			req := &http.Request{URL: next, Header: make(http.Header)}
			for _, name := range []string{"Authorization", "Cookie", "Cookie2", "Proxy-Authorization", "Www-Authenticate"} {
				req.Header.Set(name, "secret")
			}
			if err := GuardedRedirectPolicy(req, []*http.Request{{URL: previous}}); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"Authorization", "Cookie", "Cookie2", "Proxy-Authorization", "Www-Authenticate"} {
				if req.Header.Get(name) != "" {
					t.Errorf("forwarded %s across source origin boundary", name)
				}
			}
		})
	}
}

func TestRedirectSensitiveHeadersStayDroppedAfterCrossOriginHop(t *testing.T) {
	a, _ := url.Parse("https://example.com/")
	b, _ := url.Parse("https://other.example/")
	req := &http.Request{URL: a, Header: http.Header{"Authorization": []string{"secret"}}}
	if err := GuardedRedirectPolicy(req, []*http.Request{{URL: a}, {URL: b}}); err != nil {
		t.Fatal(err)
	}
	if req.Header.Get("Authorization") != "" {
		t.Fatal("credentials reintroduced when redirect returned to original host")
	}
}
func TestRedirectSameOriginPreservesHeaders(t *testing.T) {
	a, _ := url.Parse("https://example.com/")
	b, _ := url.Parse("https://example.com:443/next")
	req := &http.Request{URL: b, Header: http.Header{"Authorization": []string{"secret"}}}
	if err := GuardedRedirectPolicy(req, []*http.Request{{URL: a}}); err != nil {
		t.Fatal(err)
	}
	if req.Header.Get("Authorization") != "secret" {
		t.Fatal("same-origin credentials removed")
	}
}

func TestSOCKSRejectsWrongAuthenticationMethod(t *testing.T) {
	proxy, _ := url.Parse("socks5h://user:pass@127.0.0.1:1080")
	g := guardWith()
	g.Proxy = http.ProxyURL(proxy)
	g.DialContext = func(context.Context, string, string) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			greeting := make([]byte, 3)
			if _, err := io.ReadFull(b, greeting); err == nil {
				b.Write([]byte{5, 0})
			}
		}()
		return a, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://public.example/", nil)
	if _, err := g.NewClient().Do(req); err == nil {
		t.Fatal("proxy authentication downgrade accepted")
	}
}
func TestSOCKSHandshakeCancellationClosesConnection(t *testing.T) {
	proxy, _ := url.Parse("socks5h://127.0.0.1:1080")
	g := guardWith()
	g.Proxy = http.ProxyURL(proxy)
	entered := make(chan struct{})
	closed := make(chan struct{})
	g.DialContext = func(context.Context, string, string) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			defer close(closed)
			greeting := make([]byte, 3)
			if _, err := io.ReadFull(b, greeting); err != nil {
				return
			}
			close(entered)
			io.Copy(io.Discard, b)
		}()
		return a, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://public.example/", nil)
	result := make(chan error, 1)
	go func() {
		resp, err := g.NewClient().Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		result <- err
	}()
	select {
	case <-entered:
		cancel()
	case <-ctx.Done():
		t.Fatal("handshake did not begin")
	}
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "context canceled") {
			t.Fatalf("cancellation error=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled handshake stuck")
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled proxy connection remained open")
	}
}

func TestSOCKSCompletedTunnelOutlivesOriginalRequestContext(t *testing.T) {
	proxy, _ := url.Parse("socks5h://127.0.0.1:1080")
	g := guardWith()
	g.Proxy = http.ProxyURL(proxy)
	dials := 0
	peerDone := make(chan struct{}, 2)
	g.DialContext = func(context.Context, string, string) (net.Conn, error) {
		dials++
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			defer func() { peerDone <- struct{}{} }()
			r := bufio.NewReader(b)
			greeting := make([]byte, 3)
			if _, err := io.ReadFull(r, greeting); err != nil {
				return
			}
			if _, err := b.Write([]byte{5, 0}); err != nil {
				return
			}
			head := make([]byte, 5)
			if _, err := io.ReadFull(r, head); err != nil {
				return
			}
			if head[3] != 3 {
				return
			}
			if _, err := io.ReadFull(r, make([]byte, int(head[4])+2)); err != nil {
				return
			}
			if _, err := b.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
				return
			}
			for i := 0; i < 2; i++ {
				if _, err := http.ReadRequest(r); err != nil {
					return
				}
				if _, err := fmt.Fprint(b, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"); err != nil {
					return
				}
			}
		}()
		return a, nil
	}
	client := g.NewClient()
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://public.example/first", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	cancel()
	nextCtx, nextCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer nextCancel()
	next, _ := http.NewRequestWithContext(nextCtx, "GET", "http://public.example/second", nil)
	resp, err = client.Do(next)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if dials != 1 {
		t.Fatalf("completed tunnel was closed by expired original request: dials=%d", dials)
	}
	select {
	case <-peerDone:
	case <-nextCtx.Done():
		t.Fatal("proxy peer did not finish")
	}
}
