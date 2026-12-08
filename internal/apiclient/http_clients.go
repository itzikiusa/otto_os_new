package apiclient

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	whatwg "github.com/nlnwa/whatwg-url/url"
	"otto/internal/netguard"
	"otto/internal/sourcehttp"
)

const settingsClientsMax = 32

func (e *Executor) client(wid, user string, local bool, req ExecuteRequest) (*http.Client, func(), error) {
	return e.clientVia(wid, user, local, req, "")
}
func (e *Executor) clientVia(wid, user string, local bool, req ExecuteRequest, proxy string) (*http.Client, func(), error) {
	return e.clientViaWith(wid, user, local, req, proxy, false)
}
func (e *Executor) clientViaWith(wid, user string, local bool, req ExecuteRequest, proxy string, credentialed bool) (*http.Client, func(), error) {
	noRedirect := req.FollowRedirects != nil && !*req.FollowRedirects
	noVerify := req.VerifySSL != nil && !*req.VerifySSL
	settings := noRedirect || noVerify || proxy != "" || credentialed
	// Source prepare_request obtains its shared client before selecting the
	// optional settings client. Retain that cache/jar lifetime even for a proxy.
	if settings {
		_, release, err := e.clientViaWith(wid, user, local, ExecuteRequest{}, "", false)
		if err != nil {
			return nil, nil, err
		}
		release()
	}
	// Validate before touching caches. Transport's proxy parser must never silently
	// reinterpret a malformed explicit tunnel route as a direct connection.
	var proxyURL *url.URL
	if proxy != "" {
		parsed, err := url.Parse(proxy)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "socks5h" && parsed.Scheme != "socks5" && parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, nil, fmt.Errorf("Couldn't route through the SSH tunnel (invalid proxy URL)")
		}
		proxyURL = parsed
	}
	scope := wid + "\x1f" + user
	key := fmt.Sprintf("%s|%t", scope, local)
	if settings {
		key = fmt.Sprintf("%s|%t|%t|%t|%t|%s", scope, local, noRedirect, noVerify, credentialed, proxy)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.settingsClients == nil {
		e.settingsClients = map[string]cachedHTTP{}
	}
	now := time.Now()
	for _, cache := range []map[string]cachedHTTP{e.clients, e.settingsClients} {
		for k, v := range cache {
			if now.Sub(v.used) >= 10*time.Minute {
				v.client.CloseIdleConnections()
				delete(cache, k)
			}
		}
	}
	jar, err := e.cookieJarLocked(scope, now, false)
	if err != nil {
		return nil, nil, err
	}
	cache := e.clients
	if settings {
		cache = e.settingsClients
	}
	cached, ok := cache[key]
	if !ok {
		poolFactory, err := sourcehttp.Factory(sourcehttp.Options{IdleTimeout: 90 * time.Second, PreserveEmptyUserAgent: true})
		if err != nil {
			return nil, nil, err
		}
		var client *http.Client
		if local || proxyURL != nil {
			tr := http.DefaultTransport.(*http.Transport).Clone()
			// Source reqwest enables no compression features; retain encoded wire bodies.
			tr.DisableCompression = true
			if noVerify {
				if tr.TLSClientConfig == nil {
					tr.TLSClientConfig = &tls.Config{}
				} else {
					tr.TLSClientConfig = tr.TLSClientConfig.Clone()
				}
				tr.TLSClientConfig.InsecureSkipVerify = true
			}
			if proxyURL != nil {
				tr.Proxy = http.ProxyURL(proxyURL)
			}
			client = &http.Client{Transport: poolFactory(sourcehttp.ConnectionFactoryWithOptions(tr, sourcehttp.Options{PreserveEmptyUserAgent: true})), CheckRedirect: netguard.SourceRedirectPolicy}
		} else {
			client = e.guard.NewClientWithOptions(netguard.ClientOptions{DisableCompression: true, PreserveEmptyUserAgent: true, HTTP2Implementation: sourcehttp.HTTP2Implementation, SkipTLSVerification: noVerify, ConnectionPool: poolFactory})
		}
		if noRedirect {
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		} else if credentialed {
			client.CheckRedirect = credentialRedirectPolicy(client.CheckRedirect)
		}
		jar.used = now
		client.Jar = jar.jar
		cached = cachedHTTP{client: client, scope: scope}
		if settings && len(cache) >= settingsClientsMax {
			var oldest string
			var used time.Time
			for k, v := range cache {
				if oldest == "" || v.used.Before(used) {
					oldest, used = k, v.used
				}
			}
			cache[oldest].client.CloseIdleConnections()
			delete(cache, oldest)
		}
	}
	cached.used = now
	cache[key] = cached
	copy := *cached.client
	jar.active++
	e.jars[scope] = jar
	var once sync.Once
	release := func() {
		once.Do(func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			current := e.jars[scope]
			current.active--
			e.jars[scope] = current
		})
	}
	return &copy, release, nil
}

// sendAPIRequest preserves reqwest's explicit Cookie precedence. The client
// copy keeps the original transport and redirect policy, while cookie handling
// on each hop retains the same workspace/user jar.
func sendAPIRequest(client *http.Client, request *http.Request) (*http.Response, error) {
	if _, explicit := request.Header["Cookie"]; !explicit || client.Jar == nil {
		return client.Do(request)
	}
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	explicit := *client
	explicit.Jar = nil
	explicit.Transport = explicitCookieTransport{next: transport, jar: client.Jar}
	return explicit.Do(request)
}

type explicitCookieTransport struct {
	next http.RoundTripper
	jar  http.CookieJar
}

func (t explicitCookieTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cookieURL := *req.URL
	if req.Host != "" {
		cookieURL.Host = req.Host
	}
	if _, explicit := req.Header["Cookie"]; !explicit {
		if cookies := t.jar.Cookies(&cookieURL); len(cookies) > 0 {
			req = req.Clone(req.Context())
			for _, cookie := range cookies {
				req.AddCookie(cookie)
			}
		}
	}
	resp, err := t.next.RoundTrip(req)
	if err == nil && resp != nil {
		if cookies := resp.Cookies(); len(cookies) > 0 {
			t.jar.SetCookies(&cookieURL, cookies)
		}
	}
	return resp, err
}

func apiKeyHeaderSet(auth any) bool {
	m, ok := auth.(map[string]any)
	if !ok || stringField(m, "type", "none") != "api_key" || stringField(m, "in", "header") == "query" {
		return false
	}
	if stringField(m, "key", "") == "" {
		return false
	}
	if text, ok := m["value"].(string); ok {
		return text != ""
	}
	_, marked := MarkerRef(m["value"])
	return marked
}

func urlPortOrDefault(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func sameSiteHop(from, to *url.URL) bool {
	if from == nil || to == nil {
		return false
	}
	fromHost, toHost := from.Hostname(), to.Hostname()
	if fromHost == "" || !strings.EqualFold(fromHost, toHost) {
		return false
	}
	fromScheme, toScheme := strings.ToLower(from.Scheme), strings.ToLower(to.Scheme)
	fromPort, toPort := urlPortOrDefault(from), urlPortOrDefault(to)
	sameOrigin := fromScheme == toScheme && fromPort == toPort
	upgrade := fromScheme == "http" && toScheme == "https" && fromPort == "80" && toPort == "443"
	return sameOrigin || upgrade
}

func credentialRedirectPolicy(base func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		// Run the base policy first so WHATWG Location resolution, redirect caps,
		// and SSRF literal checks normalize and vet req.URL before sameSiteHop.
		if base != nil {
			if err := base(req, via); err != nil {
				return err
			}
		} else if len(via) > netguard.MaxRedirects {
			return errors.New("too many redirects")
		}
		if len(via) > 0 && (!sameSiteHop(via[0].URL, req.URL) || !sameSiteHop(via[len(via)-1].URL, req.URL)) {
			return http.ErrUseLastResponse
		}
		return nil
	}
}

func resolveRedirectTarget(current *url.URL, location string) (*url.URL, error) {
	if parsed, err := whatwg.ParseRef(current.String(), location); err == nil {
		if canonical, err := netguard.ParseURL(parsed.Href(false)); err == nil {
			return canonical, nil
		}
	}
	return current.Parse(location)
}

func unfollowedRedirectNote(status int, current *url.URL, location string, credentialed, guarded bool) string {
	if status < 300 || status >= 400 || location == "" || current == nil {
		return ""
	}
	next, err := resolveRedirectTarget(current, location)
	if err != nil {
		return ""
	}
	host := next.Hostname()
	if host == "" {
		host = "?"
	}
	if credentialed && !sameSiteHop(current, next) {
		return fmt.Sprintf("redirect to another host (%s) not followed because this request carries credentials", host)
	}
	if guarded && !netguard.CheckURLLiteral(next) {
		return fmt.Sprintf("redirect to %s not followed: blocked address (SSRF guard)", host)
	}
	return ""
}
