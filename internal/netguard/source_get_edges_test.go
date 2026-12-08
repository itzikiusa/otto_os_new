package netguard

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

type sourceGETFixtureTransport func(*http.Request) (*http.Response, error)

func (f sourceGETFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestSourceGETRedirectPolicyWithoutGoURLParse(t *testing.T) {
	for _, tc := range []struct {
		name, initial, location, wantAuth, wantReferer string
		loop                                           bool
		stopped                                        bool
	}{{name: "bad-percent", initial: "http://public.example/start#private", location: "//public.example//last%%tail?qr=%3", wantReferer: "http://public.example/start"}, {name: "location-no-new-basic", initial: "http://public.example/start", location: "http://u:p@public.example/end", wantReferer: "http://public.example/start"}, {name: "same-origin-keeps-initial-basic", initial: "http://alice:secret@public.example/start", location: "http://u:p@public.example/end", wantAuth: "Basic YWxpY2U6c2VjcmV0", wantReferer: "http://public.example/start"}, {name: "cross-origin-never-mints-basic", initial: "http://alice:secret@public.example/start", location: "http://u:p@other.example/end", wantReferer: "http://public.example/start"}, {name: "downgrade-no-referer", initial: "https://public.example/start#fragment", location: "http://public.example/end"}, {name: "private-stop", initial: "http://public.example/start", location: "http://127.0.0.1/private", stopped: true}, {name: "bad-location-stop", initial: "http://public.example/start", location: "http://[bad", stopped: true}, {name: "invalid-utf8-stop", initial: "http://public.example/start", location: "\xff", stopped: true}, {name: "present-empty-loops", initial: "http://public.example/start", location: "", loop: true}} {
		t.Run(tc.name, func(t *testing.T) {
			request, e := NewSourceGETRequest(context.Background(), tc.initial)
			if e != nil {
				t.Fatal(e)
			}
			hits := 0
			transport := sourceGETFixtureTransport(func(r *http.Request) (*http.Response, error) {
				hits++
				if hits > 1 && !tc.loop {
					if r.Header.Get("Authorization") != tc.wantAuth || r.Header.Get("Referer") != tc.wantReferer {
						t.Fatal(r.Header, tc)
					}
					href, e := SourceGETURL(r)
					if e != nil {
						t.Fatal(e)
					}
					if tc.name == "bad-percent" && href != "http://public.example//last%%tail?qr=%3" {
						t.Fatal(href)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header), Request: r}, nil
				}
				return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{tc.location}}, Body: io.NopCloser(strings.NewReader("redirect")), Request: r}, nil
			})
			response, e := DoSourceGET(transport, request)
			if tc.loop {
				if e == nil || !strings.Contains(e.Error(), "too many redirects") || hits != 10 {
					t.Fatal(e, hits)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			defer response.Body.Close()
			if tc.stopped {
				if hits != 1 || response.StatusCode != 302 {
					t.Fatal(hits, response.StatusCode)
				}
			} else if hits != 2 || response.StatusCode != 200 {
				t.Fatal(hits, response.StatusCode)
			}
		})
	}
}
func TestSourceGETInformationalAndSourceHeaderBounds(t *testing.T) {
	for _, tc := range []struct {
		name, wire string
		fail       bool
	}{{name: "informational", wire: "HTTP/1.1 103 Early Hints\r\nLink: </x>\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"}, {name: "header-count", wire: "HTTP/1.1 200 OK\r\n" + strings.Repeat("X-Test: a\r\n", 101) + "Content-Length: 2\r\n\r\nok", fail: true}, {name: "header-memory", wire: "HTTP/1.1 200 OK\r\nX-Test: " + strings.Repeat("x", 8192+4096*100) + "\r\nContent-Length: 2\r\n\r\nok", fail: true}} {
		t.Run(tc.name, func(t *testing.T) {
			g := sourcePercentGuard("8.8.8.8")
			g.DialContext = func(context.Context, string, string) (net.Conn, error) {
				a, b := net.Pipe()
				done := make(chan struct{})
				t.Cleanup(func() { a.Close(); b.Close(); <-done })
				go func() {
					defer close(done)
					defer b.Close()
					_, _, _ = sourceReadHeaders(bufio.NewReader(b))
					_, _ = io.WriteString(b, tc.wire)
				}()
				return a, nil
			}
			base := g.NewClient()
			defer base.CloseIdleConnections()
			transport, e := NewSourceGETTransport(SourceGETTransportOptions{Guard: g, Base: base.Transport})
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			request, e := NewSourceGETRequest(ctx, "http://public.example/a%%b")
			if e != nil {
				t.Fatal(e)
			}
			response, e := transport.RoundTrip(request)
			if tc.fail {
				if e == nil {
					response.Body.Close()
					t.Fatal("source header bound missing")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			body, e := io.ReadAll(response.Body)
			response.Body.Close()
			if e != nil || response.StatusCode != 200 || string(body) != "ok" {
				t.Fatal(response.StatusCode, string(body), e)
			}
		})
	}
}
func TestSourceGETInvalidHeadersRefusedBeforeDial(t *testing.T) {
	for _, tc := range []struct{ name, value string }{{"Bad Header", "x"}, {"X-Test", "one\r\nInjected: true"}, {"X-Test", "bad\x00value"}} {
		g := sourcePercentGuard("8.8.8.8")
		g.DialContext = func(context.Context, string, string) (net.Conn, error) {
			t.Error("invalid source header dialed")
			return nil, fmt.Errorf("bad header reached dial")
		}
		base := g.NewClient()
		defer base.CloseIdleConnections()
		transport, _ := NewSourceGETTransport(SourceGETTransportOptions{Guard: g, Base: base.Transport})
		request, _ := NewSourceGETRequest(context.Background(), "http://public.example/a%%b")
		request.Header[tc.name] = []string{tc.value}
		if _, e := transport.RoundTrip(request); e == nil {
			t.Fatal("invalid header accepted")
		}
	}
}

func TestSourceGETStickyCredentialBoundaryAndRefererSnapshot(t *testing.T) {
	for _, hosts := range [][]string{{"a.example", "b.example", "b.example"}, {"a.example", "b.example", "a.example"}, {"a.example", "b.example", "a.example", "a.example"}} {
		request, _ := NewSourceGETRequest(context.Background(), "http://alice:secret@"+hosts[0]+"/0")
		hits := 0
		transport := sourceGETFixtureTransport(func(r *http.Request) (*http.Response, error) {
			hop := hits
			hits++
			if hop > 0 && r.Header.Get("Authorization") != "" {
				t.Fatal("credential restored after crossing origin", hosts, hop, r.Header)
			}
			if hits == len(hosts) {
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
			}
			location := "http://" + hosts[hits] + "/" + fmt.Sprint(hits)
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{location}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		})
		response, e := DoSourceGET(transport, request)
		if e != nil {
			t.Fatal(e)
		}
		response.Body.Close()
	}
	for _, initialReferer := range []string{"", "http://caller.example/original"} {
		request, _ := NewSourceGETRequest(context.Background(), "http://a.example/start")
		if initialReferer != "" {
			request.Header.Set("Referer", initialReferer)
		}
		hits := 0
		transport := sourceGETFixtureTransport(func(r *http.Request) (*http.Response, error) {
			hits++
			if hits == 3 {
				if r.Header.Get("Referer") != initialReferer {
					t.Fatal("copied source original-header snapshot differs", r.Header, initialReferer)
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
			}
			location := "https://b.example/middle"
			if hits == 2 {
				location = "http://c.example/end"
			}
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{location}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		})
		response, e := DoSourceGET(transport, request)
		if e != nil {
			t.Fatal(e)
		}
		response.Body.Close()
	}
}
