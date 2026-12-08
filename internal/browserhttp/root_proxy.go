package browserhttp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"otto/internal/core"
	"otto/internal/netguard"
	"otto/internal/rustutf8"
	"otto/internal/telemetryrequest"
	"strings"
	"sync"
	"time"
)

const ProxyCSP = "sandbox allow-scripts"
const ProxyUserAgent = "Mozilla/5.0 (compatible; OttoProxy/1.0)"
const ProxyBodyCap = 20 * 1024 * 1024
const ProxyRequestTimeout = 15 * time.Second

type RootProxyOptions struct {
	Tickets *ProxyTickets
	Guard   *netguard.Guard
	// A private fixture can replace the final HTTP exchange. URL/redirect policy
	// remains outside this seam; production leaves it nil for actual pinned dials.
	Transport http.RoundTripper
}

// RootBrowserProxy is ticket-authenticated independently from the API bearer
// router. It borrows the same ticket store as NewAssistRoutes's mint handler.
// It owns its HTTP pool, request lifetime, cancellation and shutdown join.
type RootBrowserProxy struct {
	tickets  *ProxyTickets
	guard    *netguard.Guard
	client   *http.Client
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func NewRootBrowserProxy(o RootProxyOptions) (*RootBrowserProxy, error) {
	if o.Tickets == nil || o.Guard == nil || nilDependency(o.Transport) && o.Transport != nil {
		return nil, errors.New("root browser proxy requires actual shared ticket store, netguard and a non-nil transport when supplied")
	}
	options := netguard.ClientOptions{DisableCompression: true}
	if o.Transport != nil {
		options.ConnectionPool = func(netguard.ClientConnFactory) http.RoundTripper { return o.Transport }
	}
	client := o.Guard.NewClientWithOptions(options)
	client.Timeout = ProxyRequestTimeout
	transport, e := netguard.NewSourceGETTransport(netguard.SourceGETTransportOptions{Guard: o.Guard, Base: client.Transport, RawExchange: o.Transport})
	if e != nil {
		client.CloseIdleConnections()
		return nil, e
	}
	client.Transport = transport
	ctx, cancel := context.WithCancel(context.Background())
	return &RootBrowserProxy{tickets: o.Tickets, guard: o.Guard, client: client, ctx: ctx, cancel: cancel}, nil
}
func (p *RootBrowserProxy) Close() error {
	p.once.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.cancel()
		p.mu.Unlock()
		p.requests.Wait()
		p.client.CloseIdleConnections()
	})
	return nil
}
func (p *RootBrowserProxy) Handles(r *http.Request) bool {
	return r.URL.EscapedPath() == "/browser/proxy"
}
func proxyIsolation(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", ProxyCSP)
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
}
func (p *RootBrowserProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	proxyIsolation(w)
	if r.Method == http.MethodHead {
		w = headResponse{w}
	}
	if !p.Handles(r) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	telemetryrequest.SelectedRoute(r, "/browser/proxy")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		proxyErrorPage(w, r, http.StatusServiceUnavailable, "browser proxy shutting down")
		return
	}
	p.requests.Add(1)
	p.mu.Unlock()
	defer p.requests.Done()
	ctx, cancel := context.WithCancel(r.Context())
	ownerDone := make(chan struct{})
	stop := context.AfterFunc(p.ctx, func() { defer close(ownerDone); cancel() })
	defer func() {
		if !stop() {
			<-ownerDone
		}
		cancel()
	}()
	r = r.WithContext(ctx)
	p.serve(w, r)
}
func (p *RootBrowserProxy) serve(w http.ResponseWriter, r *http.Request) {
	fields, ok := query(w, r, []string{"url", "ticket"}, nil)
	if !ok {
		return
	}
	target := fields["url"]
	if target == "" {
		write(w, r, 400, core.Problem{Code: "bad_request", Message: "missing ?url= parameter"})
		return
	}
	ticket := fields["ticket"]
	if ticket == "" {
		write(w, r, 401, core.Problem{Code: "unauthorized", Message: "missing ?ticket= parameter"})
		return
	}
	if !p.tickets.Redeem(ticket, target) {
		write(w, r, 401, core.Problem{Code: "unauthorized", Message: "invalid, expired or already-used ticket"})
		return
	}
	if e := p.guard.CheckURL(r.Context(), target); e != nil {
		write(w, r, 400, core.Problem{Code: "bad_request", Message: e.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), ProxyRequestTimeout)
	defer cancel()
	request, e := netguard.NewSourceGETRequest(ctx, target)
	if e != nil {
		proxyErrorPage(w, r, 502, e.Error())
		return
	}
	request.Header.Set("User-Agent", ProxyUserAgent)
	upstream, e := netguard.DoSourceGET(p.client.Transport, request)
	if e != nil {
		proxyErrorPage(w, r, 502, e.Error())
		return
	}
	// The body belongs to this request. Join cancellation even when it races a
	// completed read; no callback may outlive the request owner's shutdown fence.
	bodyDone := make(chan struct{})
	stopBody := context.AfterFunc(r.Context(), func() { defer close(bodyDone); _ = upstream.Body.Close() })
	defer func() {
		if !stopBody() {
			<-bodyDone
		}
	}()
	contentType := proxyHeaderText(upstream.Header.Get("Content-Type"))
	body, e := ReadProxyCapped(upstream, ProxyBodyCap)
	if e != nil {
		proxyErrorPage(w, r, 502, e.Error())
		return
	}
	if strings.Contains(contentType, "text/html") {
		proxyBytes(w, r, 200, "text/html; charset=utf-8", []byte(ProxyTransformHTML(rustutf8.Lossy(body), target)))
		return
	}
	proxyBytes(w, r, 200, contentType, body)
}

// Rust HeaderValue::to_str accepts visible ASCII and HTAB only. An absent or
// non-text header produces an empty content-type, which is source-valid.
func proxyHeaderText(value string) string {
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b != '\t' && (b < 32 || b >= 127) {
			return ""
		}
	}
	return value
}
func proxyBytes(w http.ResponseWriter, r *http.Request, status int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}
func ProxyHTMLEscape(value string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&#39;").Replace(value)
}
func proxyErrorPage(w http.ResponseWriter, r *http.Request, status int, message string) {
	proxyBytes(w, r, status, "text/html; charset=utf-8", []byte("<!doctype html><html><body><h2>Proxy error</h2><pre>"+ProxyHTMLEscape(message)+"</pre></body></html>"))
}
func asciiLowerHTML(value string) string {
	b := []byte(value)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func ProxyTransformHTML(html, target string) string {
	base := `<base href="` + ProxyHTMLEscape(target) + `">`
	lower := asciiLowerHTML(html)
	if pos := strings.Index(lower, "<head>"); pos >= 0 {
		at := pos + len("<head>")
		html = html[:at] + base + html[at:]
	} else if pos := strings.Index(lower, "<head "); pos >= 0 {
		if close := strings.IndexByte(lower[pos:], '>'); close >= 0 {
			at := pos + close + 1
			html = html[:at] + base + html[at:]
		} else {
			html = base + html
		}
	} else {
		html = base + html
	}
	lower = asciiLowerHTML(html)
	if pos := strings.LastIndex(lower, "</body>"); pos >= 0 {
		return html[:pos] + ProxyPickerScript + html[pos:]
	}
	return html + ProxyPickerScript
}
func ReadProxyCapped(response *http.Response, cap int) ([]byte, error) {
	defer response.Body.Close()
	tooLarge := func() error { return fmt.Errorf("page too large (over %d MB)", cap/(1024*1024)) }
	if response.ContentLength > int64(cap) {
		return nil, tooLarge()
	}
	body, e := io.ReadAll(io.LimitReader(response.Body, int64(cap)+1))
	if e != nil {
		return nil, e
	}
	if len(body) > cap {
		return nil, tooLarge()
	}
	return body, nil
}
