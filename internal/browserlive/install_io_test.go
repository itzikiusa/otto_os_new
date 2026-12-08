package browserlive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"
)

type archiveRoundTripper func(*http.Request) (*http.Response, error)

func (f archiveRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestInstallHTTPFetcherPrivateTransport(t *testing.T) {
	client := &http.Client{Transport: archiveRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.String() != "https://example.invalid/archive" {
			t.Fatal(r)
		}
		return &http.Response{StatusCode: 200, Status: "200 OK", ContentLength: 3, Body: io.NopCloser(strings.NewReader("zip"))}, nil
	})}
	fetch := HTTPFetcher{Client: client}
	length, s, e := fetch.Open(context.Background(), "https://example.invalid/archive")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if length == nil || *length != 3 {
		t.Fatal(length)
	}
	chunk, e := s.Next(context.Background())
	if e != nil || string(chunk) != "zip" {
		t.Fatal(string(chunk), e)
	}
	chunk, e = s.Next(context.Background())
	if e != nil || chunk != nil {
		t.Fatal(chunk, e)
	}
	client.Transport = archiveRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Status: "403 Forbidden", Body: io.NopCloser(strings.NewReader("denied"))}, nil
	})
	if _, _, e = fetch.Open(context.Background(), "https://example.invalid/archive"); e == nil || !strings.Contains(e.Error(), "HTTP 403 Forbidden") {
		t.Fatal(e)
	}
	client.Transport = archiveRoundTripper(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })
	if _, _, e = fetch.Open(context.Background(), "https://example.invalid/archive"); e == nil || !strings.Contains(e.Error(), "download request failed") {
		t.Fatal(e)
	}
}
func TestInstallDittoInjectedOnly(t *testing.T) {
	calls := 0
	d := DittoExtractor{Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls++
		if name != "/usr/bin/ditto" {
			t.Fatal(name)
		}
		if len(args) != 4 || args[0] != "-x" || args[1] != "-k" || args[2] != "archive" {
			t.Fatal(args)
		}
		return []byte(" failed extraction \n"), errors.New("exit1")
	}}
	if e := d.Extract(context.Background(), "archive", t.TempDir()+"/stage"); e == nil || e.Error() != "ditto failed: failed extraction" {
		t.Fatal(e)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestInstallConnectDeadlineOwnsOnlyConnectionPhase(t *testing.T) {
	base := archiveRoundTripper(func(r *http.Request) (*http.Response, error) {
		trace := httptrace.ContextClientTrace(r.Context())
		trace.GetConn("example.invalid:443")
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	transport := connectDeadlineTransport{base: base, timeout: time.Millisecond}
	request, _ := http.NewRequest("GET", "https://example.invalid", nil)
	if _, e := transport.RoundTrip(request); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	base = archiveRoundTripper(func(r *http.Request) (*http.Response, error) {
		trace := httptrace.ContextClientTrace(r.Context())
		trace.GetConn("example.invalid:443")
		trace.GotConn(httptrace.GotConnInfo{})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("zip"))}, nil
	})
	transport.base = base
	response, e := transport.RoundTrip(request)
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	if b, e := io.ReadAll(response.Body); e != nil || string(b) != "zip" {
		t.Fatal(string(b), e)
	}
}
