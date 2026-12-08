package issues

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	whatwg "github.com/nlnwa/whatwg-url/url"
	encodingunicode "golang.org/x/text/encoding/unicode"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"otto/internal/core"
	"otto/internal/netguard"
)

type issueCachedClient struct {
	client *http.Client
	used   uint64
}

func buildIssueClient(httpsOnly bool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	c := &http.Client{Transport: tr, Timeout: 30 * time.Second}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := netguard.SourceRedirectPolicy(req, via); err != nil {
			return err
		}
		if httpsOnly && req.URL.Scheme != "https" {
			return fmt.Errorf("URL scheme is not allowed")
		}
		return nil
	}
	return c
}

func issueStatus(status int) string {
	s := strconv.Itoa(status)
	if text := http.StatusText(status); text != "" {
		s += " " + text
	}
	return s
}
func issueSnippet(body string) string {
	body = strings.TrimSpace(body)
	count := 0
	for i := range body {
		if count == 500 {
			return body[:i] + "…"
		}
		count++
	}
	return body
}
func upstreamStatus(what string, status int, body string) error {
	return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("%s failed (%s): %s", what, issueStatus(status), issueSnippet(body))}
}
func rateLimitWait(status int, headers http.Header, now time.Time) (uint64, bool) {
	raw, has := issueHeaderText(headers, "Retry-After")
	if status != 429 && !(status == 503 && has) {
		return 0, false
	}
	if has {
		raw = strings.TrimSpace(raw)
		if n, e := strconv.ParseUint(strings.TrimPrefix(raw, "+"), 10, 64); e == nil {
			return n, true
		}
		for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822} {
			if t, e := time.Parse(layout, raw); e == nil {
				secs := t.Unix() - now.Unix()
				if secs < 0 {
					secs = 0
				}
				return uint64(secs), true
			}
		}
	}
	return 1, true
}
func statusError(product, what string, status int, headers http.Header, body string) error {
	if wait, ok := rateLimitWait(status, headers, time.Now()); ok {
		return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("%s rate limited — retry in %ds", product, max(wait, 1))}
	}
	if status == 401 || status == 403 {
		return core.Error{Kind: core.Forbidden, Detail: fmt.Sprintf("%s was refused (%s): %s — the %s account's API token was rejected or lacks access; update the token on the issue account", what, issueStatus(status), issueSnippet(body), product)}
	}
	return upstreamStatus(what, status, body)
}

type atlassianTransport struct {
	base, authHeader, product string
	http                      *http.Client
	transportErr              error
}

func newAtlassianTransport(product, base, email, token string) *atlassianTransport {
	return newAtlassianTransportWithClients(product, base, email, token, issueClients)
}
func newAtlassianTransportWithClients(product, base, email, token string, clients *ClientPool) *atlassianTransport {
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte(email+":"+token))
	err := netguard.RequireTLSOrLoopback(base)
	var client *http.Client
	if err != nil {
		client = buildIssueClient(true)
	} else {
		client = clients.cached(base + "\x00" + auth)
	}
	return &atlassianTransport{base: base, authHeader: auth, product: product, http: client, transportErr: err}
}
func (t *atlassianTransport) ensureTLS() error {
	if t.transportErr != nil {
		return invalid(t.product + " base url: " + t.transportErr.Error())
	}
	return nil
}
func (t *atlassianTransport) sendRaw(ctx context.Context, method, url string, body []byte, headers http.Header, what string) (*http.Response, error) {
	if e := t.ensureTLS(); e != nil {
		return nil, e
	}
	execute := func() (*http.Response, error) {
		resp, e := t.directRaw(ctx, method, url, body, headers)
		if e != nil {
			return nil, core.Error{Kind: core.Upstream, Detail: what + " request: " + e.Error()}
		}
		return resp, nil
	}
	resp, e := execute()
	if e != nil {
		return nil, e
	}
	if wait, ok := rateLimitWait(resp.StatusCode, resp.Header, time.Now()); (method == "GET" || method == "HEAD") && ok && wait <= 10 {
		resp.Body.Close()
		timer := time.NewTimer(time.Duration(wait) * time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
			return execute()
		case <-ctx.Done():
			return nil, core.Error{Kind: core.Upstream, Detail: what + " request: " + ctx.Err().Error()}
		}
	}
	return resp, nil
}
func (t *atlassianTransport) fail(resp *http.Response, what string) error {
	defer resp.Body.Close()
	body, e := io.ReadAll(resp.Body)
	if e != nil {
		body = nil
	}
	return statusError(t.product, what, resp.StatusCode, resp.Header, issueLossyText(body))
}
func (t *atlassianTransport) check(resp *http.Response, what string) (*http.Response, error) {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	return nil, t.fail(resp, what)
}
func (t *atlassianTransport) send(ctx context.Context, method, url string, body []byte, headers http.Header, what string) (*http.Response, error) {
	resp, e := t.sendRaw(ctx, method, url, body, headers, what)
	if e != nil {
		return nil, e
	}
	return t.check(resp, what)
}

// directRaw is the source request.send path: verification reads deliberately
// bypass normal Atlassian retry classification.
func (t *atlassianTransport) directRaw(ctx context.Context, method, target string, body []byte, headers http.Header) (*http.Response, error) {
	req, e := newIssueRequest(ctx, method, target, bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	req.Header = headers.Clone()
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set("Authorization", t.authHeader)
	return t.http.Do(req)
}

func issueLossyText(raw []byte) string {
	decoded, _ := encodingunicode.UTF8.NewDecoder().Bytes(raw)
	return string(decoded)
}

func issueHeaderText(headers http.Header, key string) (string, bool) {
	values := headers.Values(key)
	if len(values) == 0 {
		return "", false
	}
	raw := values[0]
	for _, b := range []byte(raw) {
		if !(b >= 32 && b < 127 || b == '\t') {
			return "", false
		}
	}
	return raw, true
}

// reqwest::Url parses the initial request with WHATWG, as it does redirects.
func newIssueRequest(ctx context.Context, method, target string, body io.Reader) (*http.Request, error) {
	u, e := whatwg.Parse(target)
	if e != nil {
		return nil, e
	}
	return http.NewRequestWithContext(ctx, method, u.Href(false), body)
}
