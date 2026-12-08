package browserhttp

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"otto/internal/netguard"
	"strings"
	"sync"
	"testing"
	"time"
)

type rootSourceReceipt struct {
	line   string
	header http.Header
}

type sourceProxyExchange func(*http.Request) (*http.Response, error)

func (f sourceProxyExchange) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRootSourceGETExplicitExchangeDoesNotFallThroughToNetwork(t *testing.T) {
	tickets := NewProxyTickets(nil)
	g := &netguard.Guard{Resolver: privateResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, DialContext: func(context.Context, string, string) (net.Conn, error) {
		t.Error("explicit final exchange unexpectedly dialed")
		return nil, fmt.Errorf("unexpected dial")
	}}
	h, err := NewRootBrowserProxy(RootProxyOptions{Tickets: tickets, Guard: g, Transport: sourceProxyExchange(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/plain"}}, Body: io.NopCloser(strings.NewReader("ok")), ContentLength: 2, Request: r}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	target := "http://public.example/a%%b"
	ticket, _ := tickets.Mint(target, time.Minute)
	w := call(h, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
	if w.Code != 200 || w.Body.String() != "ok" {
		t.Fatal(w.Code, w.Body.String())
	}
}

func rootSourceFixture(t *testing.T, respond func(int, rootSourceReceipt) string) (*RootBrowserProxy, *ProxyTickets, *[]rootSourceReceipt, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	receipts := []rootSourceReceipt{}
	tickets := NewProxyTickets(nil)
	g := &netguard.Guard{Resolver: privateResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}
	g.DialContext = func(_ context.Context, network, address string) (net.Conn, error) {
		if address != "93.184.216.34:80" {
			return nil, fmt.Errorf("unvetted root proxy dial %s", address)
		}
		a, b := net.Pipe()
		_ = a.SetDeadline(time.Now().Add(5 * time.Second))
		_ = b.SetDeadline(time.Now().Add(5 * time.Second))
		done := make(chan struct{})
		t.Cleanup(func() { a.Close(); b.Close(); <-done })
		go func() {
			defer close(done)
			defer b.Close()
			reader := bufio.NewReader(b)
			line, e := reader.ReadString('\n')
			if e != nil {
				return
			}
			header := make(http.Header)
			for {
				part, e := reader.ReadString('\n')
				if e != nil {
					return
				}
				if part == "\r\n" {
					break
				}
				key, value, ok := strings.Cut(strings.TrimSuffix(part, "\r\n"), ":")
				if ok {
					header.Add(key, strings.TrimSpace(value))
				}
			}
			receipt := rootSourceReceipt{line: strings.TrimSuffix(line, "\r\n"), header: header}
			mu.Lock()
			receipts = append(receipts, receipt)
			index := len(receipts)
			mu.Unlock()
			_, _ = io.WriteString(b, respond(index, receipt))
		}()
		return a, nil
	}
	handler, e := NewRootBrowserProxy(RootProxyOptions{Tickets: tickets, Guard: g})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { handler.Close() })
	return handler, tickets, &receipts, &mu
}
func TestRootSourceGETMalformedPathAndLocationActualWire(t *testing.T) {
	for _, target := range []string{"http://public.example//first%%path?qr=%3", "http://public.example/start#fragment"} {
		t.Run(target, func(t *testing.T) {
			handler, tickets, receipts, mu := rootSourceFixture(t, func(index int, r rootSourceReceipt) string {
				if strings.Contains(r.line, " /start ") {
					return "HTTP/1.1 302 Found\r\nLocation: //public.example//last%%tail?qr=%3\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
				}
				return "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"
			})
			ticket, _ := tickets.Mint(target, 60*time.Second)
			w := call(handler, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
			if w.Code != 200 || w.Body.String() != "ok" {
				t.Fatal(w.Code, w.Body.String())
			}
			mu.Lock()
			defer mu.Unlock()
			last := (*receipts)[len(*receipts)-1]
			if strings.Contains(target, "start") {
				if last.line != "GET //last%%tail?qr=%3 HTTP/1.1" || last.header.Get("Referer") != "http://public.example/start" {
					t.Fatal(last)
				}
			} else if last.line != "GET //first%%path?qr=%3 HTTP/1.1" {
				t.Fatal(last)
			}
			checkProxyIsolation(t, w)
		})
	}
}
func TestRootSourceGETRedirectLocationNeverMintsBasic(t *testing.T) {
	for _, tc := range []struct{ initial, location, wantAuth string }{{"http://public.example/start", "http://u:p@public.example/end", ""}, {"http://alice:secret@public.example/start", "http://u:p@public.example/end", "Basic YWxpY2U6c2VjcmV0"}, {"http://alice:secret@public.example/start", "http://u:p@other.example/end", ""}} {
		t.Run(tc.initial+tc.location, func(t *testing.T) {
			handler, tickets, receipts, mu := rootSourceFixture(t, func(index int, r rootSourceReceipt) string {
				if index == 1 {
					return "HTTP/1.1 302 Found\r\nLocation: " + tc.location + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
				}
				return "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"
			})
			ticket, _ := tickets.Mint(tc.initial, 60*time.Second)
			w := call(handler, "GET", "/browser/proxy?url="+url.QueryEscape(tc.initial)+"&ticket="+ticket, "")
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			mu.Lock()
			defer mu.Unlock()
			if len(*receipts) != 2 || (*receipts)[1].header.Get("Authorization") != tc.wantAuth {
				t.Fatal(*receipts, tc.wantAuth)
			}
		})
	}
}
func TestRootSourceGETEmptyAndMalformedLocation(t *testing.T) {
	for _, tc := range []struct {
		location     string
		status, hits int
	}{{"", 502, 10}, {"http://[bad", 200, 1}} {
		handler, tickets, receipts, mu := rootSourceFixture(t, func(int, rootSourceReceipt) string {
			return "HTTP/1.1 302 Found\r\nLocation: " + tc.location + "\r\nContent-Type: text/plain\r\nContent-Length: 8\r\nConnection: close\r\n\r\nredirect"
		})
		target := "http://public.example/start"
		ticket, _ := tickets.Mint(target, 60*time.Second)
		w := call(handler, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
		mu.Lock()
		hits := len(*receipts)
		mu.Unlock()
		if w.Code != tc.status || hits != tc.hits {
			t.Fatal(tc, w.Code, w.Body.String(), hits)
		}
		checkProxyIsolation(t, w)
	}
}
