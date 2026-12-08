package browser

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"otto/internal/netguard"
	"strings"
	"sync"
	"testing"
	"time"
)

type sourceGetReaderResolver struct{}

func (sourceGetReaderResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
}
func TestSourceGETReaderFetchAcceptedPathAndRedirect(t *testing.T) {
	for _, initial := range []string{"/valid", "//other.example/a%%b", "/redirect"} {
		t.Run(initial, func(t *testing.T) {
			var mu sync.Mutex
			var lines []string
			g := &netguard.Guard{Resolver: sourceGetReaderResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}
			g.DialContext = func(_ context.Context, network, address string) (net.Conn, error) {
				if address != "8.8.8.8:80" {
					return nil, fmt.Errorf("unvetted reader dial %s", address)
				}
				a, b := net.Pipe()
				_ = a.SetDeadline(time.Now().Add(5 * time.Second))
				_ = b.SetDeadline(time.Now().Add(5 * time.Second))
				done := make(chan struct{})
				t.Cleanup(func() { a.Close(); b.Close(); <-done })
				go func() {
					defer close(done)
					defer b.Close()
					r := bufio.NewReader(b)
					line, e := r.ReadString('\n')
					if e != nil {
						return
					}
					headers := make(http.Header)
					for {
						h, e := r.ReadString('\n')
						if e != nil {
							return
						}
						if h == "\r\n" {
							break
						}
						key, value, ok := strings.Cut(strings.TrimSuffix(h, "\r\n"), ":")
						if ok {
							headers.Add(key, strings.TrimSpace(value))
						}
					}
					if headers.Get("User-Agent") != "" || headers.Get("Accept-Encoding") != "" {
						t.Error("source plain reader adds no UA/compression headers", headers)
					}
					mu.Lock()
					lines = append(lines, strings.TrimSuffix(line, "\r\n"))
					mu.Unlock()
					if strings.Contains(line, " /redirect ") {
						_, _ = io.WriteString(b, "HTTP/1.1 302 Found\r\nLocation: //public.example//last%%tail?qr=%3\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
					} else {
						_, _ = io.WriteString(b, "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: 9\r\nConnection: close\r\n\r\n<p>ok</p>")
					}
				}()
				return a, nil
			}
			fetcher := NewFetcher(g)
			defer fetcher.Close()
			body, e := fetcher.FetchRaw(context.Background(), "http://public.example"+initial)
			if e != nil || body != "<p>ok</p>" {
				t.Fatal(body, e)
			}
			mu.Lock()
			defer mu.Unlock()
			last := "GET " + initial + " HTTP/1.1"
			if initial == "/redirect" {
				last = "GET //last%%tail?qr=%3 HTTP/1.1"
			}
			if len(lines) == 0 || lines[len(lines)-1] != last {
				t.Fatal(lines, last)
			}
		})
	}
}
