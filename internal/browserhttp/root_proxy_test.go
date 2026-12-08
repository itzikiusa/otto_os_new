package browserhttp

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"otto/internal/netguard"
	"strings"
	"testing"
	"time"
)

type proxyTransport func(*http.Request) (*http.Response, error)

func (f proxyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func proxyFixture(t *testing.T, transport http.RoundTripper) (*RootBrowserProxy, *ProxyTickets) {
	t.Helper()
	tickets := NewProxyTickets(nil)
	guard := &netguard.Guard{Resolver: privateResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}
	proxy, e := NewRootBrowserProxy(RootProxyOptions{Tickets: tickets, Guard: guard, Transport: transport})
	if e != nil {
		t.Fatal(e)
	}
	return proxy, tickets
}
func checkProxyIsolation(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Header().Get("Content-Security-Policy") != "sandbox allow-scripts" || strings.Contains(w.Header().Get("Content-Security-Policy"), "allow-same-origin") || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Header())
	}
}
func TestRootBrowserProxySourceErrorIsolationAndTokenRefusal(t *testing.T) {
	proxy, tickets := proxyFixture(t, proxyTransport(func(*http.Request) (*http.Response, error) { t.Fatal("fetch after refusal"); return nil, nil }))
	ticket, e := tickets.Mint("http://127.0.0.1:7700/", 60*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	for _, uri := range []string{"/browser/proxy", "/browser/proxy?url=https%3A%2F%2Fexample.com%2F", "/browser/proxy?url=https%3A%2F%2Fexample.com%2F&ticket=nope", "/browser/proxy?url=http%3A%2F%2F127.0.0.1%3A7700%2F&ticket=" + ticket} {
		w := call(proxy, "GET", uri, "")
		if w.Code >= 200 && w.Code < 300 {
			t.Fatal(uri, w.Code)
		}
		checkProxyIsolation(t, w)
	}
	w := call(proxy, "GET", "/browser/proxy?url=https%3A%2F%2Fexample.com%2F&token=anything", "")
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestRootBrowserProxySourceEscapingAndInjection(t *testing.T) {
	url := `https://x.example/"><script>alert(1)</script>`
	out := ProxyTransformHTML("<html><head></head><body></body></html>", url)
	if strings.Contains(out, "<script>alert(1)") || !strings.Contains(out, `<base href="https://x.example/&quot;&gt;&lt;script&gt;alert(1)&lt;/script&gt;">`) || !strings.Contains(out, "otto-element") {
		t.Fatal(out)
	}
	for _, tc := range []struct{ html, want string }{{"前İ<HEAD></HEAD><BODY></BODY>", `前İ<HEAD><base href="u">`}, {`<head data-x="y"><body>x</body>`, `<head data-x="y"><base href="u">`}, {"<head broken", `<base href="u"><head broken`}, {"<html>plain</html>", `<base href="u"><html>plain</html>`}} {
		out := ProxyTransformHTML(tc.html, "u")
		if !strings.HasPrefix(out, tc.want) || strings.Count(out, ProxyPickerScript) != 1 {
			t.Fatal(out)
		}
	}
	if got := ProxyHTMLEscape(`&<>"'`); got != "&amp;&lt;&gt;&quot;&#39;" {
		t.Fatal(got)
	}
}
func TestRootBrowserProxySourceBodyCap(t *testing.T) {
	for _, tc := range []struct {
		body   string
		length int64
		cap    int
		fail   bool
		want   int
	}{{strings.Repeat("x", 4096), 4096, 1024, true, 0}, {strings.Repeat("y", 8192), -1, 1024, true, 0}, {strings.Repeat("x", 4096), 4096, 8192, false, 4096}} {
		response := &http.Response{Body: io.NopCloser(strings.NewReader(tc.body)), ContentLength: tc.length}
		b, e := ReadProxyCapped(response, tc.cap)
		if tc.fail && e == nil || !tc.fail && (e != nil || len(b) != tc.want) {
			t.Fatal(len(b), e)
		}
	}
}
func TestRootBrowserProxyFetchHTMLRawAndSharedTickets(t *testing.T) {
	hits := 0
	var request *http.Request
	proxy, tickets := proxyFixture(t, proxyTransport(func(r *http.Request) (*http.Response, error) {
		hits++
		request = r
		return &http.Response{StatusCode: 404, Header: http.Header{"Content-Type": []string{"text/html; charset=utf-8"}, "Set-Cookie": []string{"upstream=secret"}, "Location": []string{"http://upstream.invalid/"}}, Body: io.NopCloser(strings.NewReader("<HEAD></HEAD><BODY>ok</BODY>")), ContentLength: -1, Request: r}, nil
	}))
	target := "https://1.1.1.1/page"
	ticket, _ := tickets.Mint(target, 60*time.Second)
	r := httptest.NewRequest("GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, nil)
	r.Header.Set("Authorization", "Bearer private")
	r.Header.Set("Cookie", "daemon=private")
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `<base href="https://1.1.1.1/page">`) || !strings.Contains(w.Body.String(), ProxyPickerScript) {
		t.Fatal(w.Code, w.Body.String())
	}
	checkProxyIsolation(t, w)
	if request.Method != "GET" || request.Header.Get("User-Agent") != "Mozilla/5.0 (compatible; OttoProxy/1.0)" || request.Header.Get("Cookie") != "" || request.Header.Get("Authorization") != "" || request.Header.Get("Accept-Encoding") != "" || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Location") != "" {
		t.Fatal(request.Header, w.Header())
	}
	w = call(proxy, "GET", r.URL.String(), "")
	if w.Code != 401 || hits != 1 {
		t.Fatal(w.Code, hits)
	}
	fresh, _ := tickets.Mint(target, 60*time.Second)
	w = call(proxy, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+fresh, "")
	if w.Code != 200 || hits != 2 || request.Header.Get("Cookie") != "" {
		t.Fatal(w.Code, hits, request.Header)
	}
	proxy, tickets = proxyFixture(t, proxyTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 500, Header: http.Header{"Content-Type": []string{"application/octet-stream"}}, Body: io.NopCloser(strings.NewReader("\x00bytes\xff")), ContentLength: 7, Request: r}, nil
	}))
	ticket, _ = tickets.Mint(target, 60*time.Second)
	w = call(proxy, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
	if w.Code != 200 || w.Body.String() != "\x00bytes\xff" || w.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatal(w.Code, w.Body.Bytes(), w.Header())
	}
	checkProxyIsolation(t, w)
}
func TestRootBrowserProxyFailureAndMethodBoundaries(t *testing.T) {
	proxy, tickets := proxyFixture(t, proxyTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New(`<script>bad</script>`) }))
	target := "https://1.1.1.1/page"
	ticket, _ := tickets.Mint(target, 60*time.Second)
	w := call(proxy, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
	if w.Code != 502 || strings.Contains(w.Body.String(), "<script>bad</script>") || !strings.Contains(w.Body.String(), "&lt;script&gt;bad&lt;/script&gt;") {
		t.Fatal(w.Code, w.Body.String())
	}
	checkProxyIsolation(t, w)
	w = call(proxy, "POST", "/browser/proxy", "")
	if w.Code != 405 || w.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(w.Code, w.Header())
	}
	checkProxyIsolation(t, w)
	w = call(proxy, "GET", "/browser/proxy?url=a&url=b&ticket=unused", "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	checkProxyIsolation(t, w)
}

func TestRootBrowserProxyCloseCancelsAndJoinsOwnedRequests(t *testing.T) {
	entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	proxy, tickets := proxyFixture(t, proxyTransport(func(r *http.Request) (*http.Response, error) {
		close(entered)
		<-r.Context().Done()
		close(cancelled)
		<-release
		return nil, r.Context().Err()
	}))
	target := "https://1.1.1.1/blocked"
	ticket, _ := tickets.Mint(target, 60*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		call(proxy, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("request not admitted")
	}
	closed := make(chan error, 1)
	go func() { closed <- proxy.Close() }()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("close did not cancel")
	}
	select {
	case e := <-closed:
		t.Fatal("close escaped unjoined exchange", e)
	default:
	}
	close(release)
	if e := <-closed; e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request did not finish after joined close")
	}
	w := call(proxy, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	checkProxyIsolation(t, w)
}

func TestRootBrowserProxySourceCanonicalURLRequest(t *testing.T) {
	seen := ""
	proxy, tickets := proxyFixture(t, proxyTransport(func(r *http.Request) (*http.Response, error) {
		seen = r.URL.String()
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/plain"}}, Body: io.NopCloser(strings.NewReader("ok")), ContentLength: 2, Request: r}, nil
	}))
	target := `https:\\1.1.1.1\path`
	ticket, _ := tickets.Mint(target, 60*time.Second)
	w := call(proxy, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
	if w.Code != 200 || seen != "https://1.1.1.1/path" {
		t.Fatal(w.Code, w.Body.String(), seen)
	}
}

func TestRootBrowserProxyRedirectPolicyAndHEAD(t *testing.T) {
	hits := 0
	proxy, tickets := proxyFixture(t, proxyTransport(func(r *http.Request) (*http.Response, error) {
		hits++
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"http://127.0.0.1/private"}, "Content-Type": []string{"text/plain"}}, Body: io.NopCloser(strings.NewReader("redirect body")), ContentLength: 13, Request: r}, nil
	}))
	target := "https://1.1.1.1/page"
	ticket, _ := tickets.Mint(target, 60*time.Second)
	w := call(proxy, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
	if w.Code != 200 || w.Body.String() != "redirect body" || hits != 1 {
		t.Fatal(w.Code, w.Body.String(), hits)
	}
	checkProxyIsolation(t, w)
	ticket, _ = tickets.Mint(target, 60*time.Second)
	w = call(proxy, "HEAD", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "13" || hits != 2 {
		t.Fatal(w.Code, w.Body.String(), w.Header(), hits)
	}
	if tickets.Redeem(ticket, target) {
		t.Fatal("HEAD did not consume its ticket")
	}
	checkProxyIsolation(t, w)
}
func TestRootBrowserProxyContentTypeCaseAndHeaderText(t *testing.T) {
	for _, ct := range []string{"Text/HTML", "text/html\u00e9", ""} {
		proxy, tickets := proxyFixture(t, proxyTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{ct}}, Body: io.NopCloser(strings.NewReader("<body>raw</body>")), ContentLength: 16, Request: r}, nil
		}))
		target := "https://1.1.1.1/page"
		ticket, _ := tickets.Mint(target, 60*time.Second)
		w := call(proxy, "GET", "/browser/proxy?url="+url.QueryEscape(target)+"&ticket="+ticket, "")
		if w.Code != 200 || w.Body.String() != "<body>raw</body>" {
			t.Fatal(ct, w.Code, w.Body.String())
		}
		if ct != "Text/HTML" && w.Header().Get("Content-Type") != "" {
			t.Fatal(ct, w.Header())
		}
		checkProxyIsolation(t, w)
	}
}
