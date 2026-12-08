package netguard

import (
	"bufio"
	"context"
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

type sourcePercentResolver struct{ addresses []netip.Addr }

func (r sourcePercentResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return r.addresses, nil
}
func sourcePercentGuard(addresses ...string) *Guard {
	r := sourcePercentResolver{}
	for _, s := range addresses {
		r.addresses = append(r.addresses, netip.MustParseAddr(s))
	}
	return &Guard{Resolver: r, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}
}

// Current production APICLIENT constructor boundary, without a fake URL parser.
// A qualified repair must replace this helper with the shared real constructor,
// preserving all source request-line assertions rather than escaping '%' anew.
func currentSourceRequestBoundary(ctx context.Context, target string) (*http.Request, error) {
	return NewSourceGETRequest(ctx, target)
}

func sourcePercentPeer(t *testing.T, observed chan<- string) net.Conn {
	t.Helper()
	a, b := net.Pipe()
	_ = a.SetDeadline(time.Now().Add(time.Second))
	_ = b.SetDeadline(time.Now().Add(time.Second))
	t.Cleanup(func() { a.Close(); b.Close() })
	go func() {
		defer b.Close()
		r := bufio.NewReader(b)
		line, e := r.ReadString('\n')
		if e != nil {
			observed <- "read error: " + e.Error()
			return
		}
		for {
			header, e := r.ReadString('\n')
			if e != nil {
				observed <- "header error: " + e.Error()
				return
			}
			if header == "\r\n" {
				break
			}
		}
		observed <- strings.TrimSuffix(line, "\r\n")
		_, _ = io.WriteString(b, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
	}()
	return a
}
func TestSourcePercentPublicURLGuardAndPrivateWire(t *testing.T) {
	for _, target := range []string{"/a%%b?r=1", "/aaa%", "/aaa%?r=1", "/aa%2", "/aa%2?r=1", "/a/b?qr=%3", "/a%20b?qr=%31", "/bucket/a%2fb?x=%2F", "/a?", "//other.example/a%%b", "///a%?"} {
		t.Run(target, func(t *testing.T) {
			g := sourcePercentGuard("8.8.8.8")
			raw := "http://public.example" + target
			if e := g.CheckURL(context.Background(), raw); e != nil {
				t.Fatalf("source URL/HTTP dependency accepts this path; guard rejected it: %v", e)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			request, e := currentSourceRequestBoundary(ctx, raw)
			if e != nil {
				t.Fatalf("source request construction rejected accepted URL: %v", e)
			}
			observed := make(chan string, 1)
			g.DialContext = func(_ context.Context, network, address string) (net.Conn, error) {
				if network != "tcp" || address != "8.8.8.8:80" {
					return nil, fmt.Errorf("unvetted dial %s %s", network, address)
				}
				return sourcePercentPeer(t, observed), nil
			}
			client := g.NewClientWithOptions(ClientOptions{DisableCompression: true})
			qualified, e := NewSourceGETTransport(SourceGETTransportOptions{Guard: g, Base: client.Transport})
			if e != nil {
				t.Fatal(e)
			}
			client.Transport = qualified
			defer client.CloseIdleConnections()
			response, e := client.Do(request)
			if e != nil {
				t.Fatal(e)
			}
			_, _ = io.Copy(io.Discard, response.Body)
			response.Body.Close()
			select {
			case line := <-observed:
				want := "GET " + target + " HTTP/1.1"
				if line != want {
					t.Fatalf("source origin-form request changed: %q want %q", line, want)
				}
			case <-ctx.Done():
				t.Fatal("no private wire receipt")
			}
		})
	}
}
func TestSourcePercentHostAuthorityGuardRemainsStrict(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1/a%%b", "http://public.example@127.0.0.1/aaa%", "http://127%2e0%2e0%2e1/aa%2", "http://%31%32%37.0.0.1/a%", "http://[::1]/a%", "http://exa%mple.com/a%", "http://public.example:bad/a%"} {
		g := sourcePercentGuard("8.8.8.8")
		if e := g.CheckURL(context.Background(), raw); e == nil {
			t.Fatal("host/scheme/port guard weakened", raw)
		}
	}
	g := sourcePercentGuard("8.8.8.8", "127.0.0.1")
	if e := g.CheckURL(context.Background(), "http://public.example/aaa%"); e == nil {
		t.Fatal("mixed DNS answers accepted")
	}
}
