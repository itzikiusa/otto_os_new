// Package netguard centralizes outbound user-URL SSRF policy. Preflight checks
// alone cannot prevent DNS rebinding: use Guard.NewClient or dial only addresses
// returned by ResolveChecked. Owner-configured local/tunnel clients opt out at
// their call site; the default guarded client does not silently allow them.
package netguard

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	whatwgerrors "github.com/nlnwa/whatwg-url/errors"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const MaxRedirects = 10

// Error is a rejected URL/address or failed resolution. Cause preserves context
// cancellation and resolver errors for errors.Is and errors.As.
type Error struct {
	Message string
	Cause   error
}

func (e *Error) Error() string                { return e.Message }
func (e *Error) Unwrap() error                { return e.Cause }
func reject(format string, args ...any) error { return &Error{Message: fmt.Sprintf(format, args...)} }

// Resolver resolves once per connection. Every answer must pass policy.
type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}
type Guard struct {
	// Proxy defaults to source-compatible environment selection. Return nil for direct connections.
	Proxy       func(*http.Request) (*url.URL, error)
	Resolver    Resolver
	DialContext func(context.Context, string, string) (net.Conn, error)
}

func (g *Guard) resolver() Resolver {
	if g != nil && g.Resolver != nil {
		return g.Resolver
	}
	return net.DefaultResolver
}

func IsBlockedIP(ip netip.Addr) bool {
	if ip.Is4() {
		return blockedV4(ip)
	}
	if !ip.Is6() {
		return true
	}
	if embedded, ok := embeddedV4(ip); ok && blockedV4(embedded) {
		return true
	}
	b := ip.As16()
	s0 := binary.BigEndian.Uint16(b[:2])
	s1 := binary.BigEndian.Uint16(b[2:4])
	s2 := binary.BigEndian.Uint16(b[4:6])
	return ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || s0&0xfe00 == 0xfc00 || s0&0xffc0 == 0xfe80 || s0&0xffc0 == 0xfec0 || (s0 == 0x64 && s1 == 0xff9b && s2 == 1) || (s0 == 0x2001 && s1 == 0xdb8)
}
func blockedV4(ip netip.Addr) bool {
	b := ip.As4()
	return b[0] == 127 || privateV4(b) || b[0] == 169 && b[1] == 254 || b[0] == 0 || b[0] >= 224 || b[0] == 100 && b[1]&0xc0 == 0x40 || b[0] == 192 && b[1] == 0 && b[2] == 0 || b[0] == 198 && b[1]&0xfe == 18 || b[0] == 192 && b[1] == 0 && b[2] == 2 || b[0] == 198 && b[1] == 51 && b[2] == 100 || b[0] == 203 && b[1] == 0 && b[2] == 113
}
func privateV4(b [4]byte) bool {
	return b[0] == 10 || b[0] == 172 && b[1]&0xf0 == 16 || b[0] == 192 && b[1] == 168
}
func embeddedV4(ip netip.Addr) (netip.Addr, bool) {
	if ip.Is4In6() {
		return ip.Unmap(), true
	}
	b := ip.As16()
	zero := true
	for _, v := range b[:12] {
		if v != 0 {
			zero = false
			break
		}
	}
	if zero && !ip.IsUnspecified() && !ip.IsLoopback() {
		return netip.AddrFrom4([4]byte(b[12:16])), true
	}
	if b[0] == 0 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b {
		allZero := true
		for _, v := range b[4:12] {
			if v != 0 {
				allZero = false
				break
			}
		}
		if allZero {
			return netip.AddrFrom4([4]byte(b[12:16])), true
		}
	}
	if b[0] == 0x20 && b[1] == 2 {
		return netip.AddrFrom4([4]byte(b[2:6])), true
	}
	if b[0] == 0x20 && b[1] == 1 && b[2] == 0 && b[3] == 0 {
		return netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]}), true
	}
	return netip.Addr{}, false
}
func schemeAllowed(s string) bool {
	switch strings.ToLower(s) {
	case "http", "https", "ws", "wss", "grpc", "grpcs":
		return true
	}
	return false
}
func specialScheme(s string) bool {
	switch strings.ToLower(s) {
	case "http", "https", "ws", "wss":
		return true
	}
	return false
}

// normalizedHost uses the same WHATWG host rules as the source Url parser,
// including IDNA, numeric IPv4, escaped hosts, and special-scheme recovery.
func normalizedHost(u *url.URL) (string, error) {
	if u == nil {
		return "", reject("url has no host")
	}
	canonical, err := parseURL(u.String())
	if err != nil {
		return "", err
	}
	host := canonical.Hostname()
	if host == "" {
		return "", reject("url has no host")
	}
	return host, nil
}

// ParseURL canonicalizes source-style WHATWG input before passing it to a
// stdlib request constructor (which otherwise rejects some accepted raw forms).
func ParseURL(raw string) (*url.URL, error) { return parseURL(raw) }
func parseURL(raw string) (*url.URL, error) {
	parsed, err := whatwg.Parse(raw)
	if err != nil {
		return nil, urlParseFailure(err)
	}
	canonical, err := url.Parse(parsed.Href(false))
	if err != nil {
		return nil, urlParseFailure(err)
	}
	return canonical, nil
}

// Parser diagnostics are reason-only at the source URL boundary. The WHATWG
// implementation's Error() also includes the complete input, including userinfo;
// reconstruct its typed diagnostic rather than retaining that private input in
// either the public message or an unwrap-accessible cause.
func urlParseFailure(err error) error {
	var validation *whatwgerrors.ValidationError
	var reason error
	if errors.As(err, &validation) {
		reason = whatwgerrors.ErrorWithDescr(validation.Type(), validation.Description(), "", validation.Failure())
	} else {
		var wrapped *url.Error
		if errors.As(err, &wrapped) {
			reason = wrapped.Err
		} else {
			reason = errors.New("URL parser rejected input")
		}
	}
	return &Error{Message: "invalid url: " + reason.Error(), Cause: reason}
}

func hostPort(raw string) (string, uint16, error) {
	u, err := sourceAuthority(raw)
	if err != nil {
		return "", 0, err
	}
	if !schemeAllowed(u.Scheme) {
		return "", 0, reject("blocked url scheme: %s", u.Scheme)
	}
	host, err := normalizedHost(u)
	if err != nil {
		return "", 0, err
	}
	port := uint16(80)
	if u.Scheme == "https" || u.Scheme == "wss" {
		port = 443
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return "", 0, reject("invalid url port: %s", p)
		}
		port = uint16(n)
	}
	return host, port, nil
}

// RequireTLSOrLoopback is configuration-time, DNS-free credential protection.
func RequireTLSOrLoopback(raw string) error {
	u, err := parseURL(raw)
	if err != nil {
		return err
	}
	switch u.Scheme {
	case "https", "wss", "grpcs":
		return nil
	case "http", "ws", "grpc":
	default:
		return reject("blocked url scheme: %s", u.Scheme)
	}
	host, err := normalizedHost(u)
	if err != nil {
		return err
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	if ip, err := netip.ParseAddr(host); err == nil && !ip.Is4In6() && ip.IsLoopback() {
		return nil
	}
	return reject("%s is reached over plain %s — credentials would travel unencrypted; use https (plain http is allowed for localhost only)", host, u.Scheme)
}
func IsExplicitLocalTarget(u *url.URL) bool {
	if u == nil || !schemeAllowed(u.Scheme) {
		return false
	}
	host, err := normalizedHost(u)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	if ip.Is4() {
		b := ip.As4()
		return b[0] == 127 || privateV4(b) || b[0] == 100 && b[1]&0xc0 == 0x40
	}
	if ip.Is4In6() {
		b := ip.Unmap().As4()
		return b[0] == 127 || privateV4(b)
	}
	b := ip.As16()
	return ip.IsLoopback() || binary.BigEndian.Uint16(b[:2])&0xfe00 == 0xfc00
}
func CheckURLLiteral(u *url.URL) bool {
	if u == nil || !schemeAllowed(u.Scheme) {
		return false
	}
	host, err := normalizedHost(u)
	if err != nil {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return !IsBlockedIP(ip)
	}
	return true
}
func (g *Guard) ResolveHostChecked(ctx context.Context, host string, port uint16) ([]netip.AddrPort, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if IsBlockedIP(ip) {
			return nil, reject("blocked address %s (SSRF guard)", ip)
		}
		return []netip.AddrPort{netip.AddrPortFrom(ip, port)}, nil
	}
	ips, err := g.resolver().LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, &Error{Message: fmt.Sprintf("dns resolution failed for %s: %v", host, err), Cause: err}
	}
	if len(ips) == 0 {
		return nil, reject("host %s did not resolve", host)
	}
	out := make([]netip.AddrPort, 0, len(ips))
	for _, ip := range ips {
		if IsBlockedIP(ip) {
			return nil, reject("blocked address %s for host %s (SSRF guard)", ip, host)
		}
		out = append(out, netip.AddrPortFrom(ip, port))
	}
	return out, nil
}
func (g *Guard) ResolveChecked(ctx context.Context, raw string) (string, []netip.AddrPort, error) {
	host, port, err := hostPort(raw)
	if err != nil {
		return "", nil, err
	}
	addrs, err := g.ResolveHostChecked(ctx, host, port)
	return host, addrs, err
}
func (g *Guard) CheckURL(ctx context.Context, raw string) error {
	_, _, err := g.ResolveChecked(ctx, raw)
	return err
}
func ResolveHostChecked(ctx context.Context, host string, port uint16) ([]netip.AddrPort, error) {
	return (&Guard{}).ResolveHostChecked(ctx, host, port)
}
func ResolveChecked(ctx context.Context, raw string) (string, []netip.AddrPort, error) {
	return (&Guard{}).ResolveChecked(ctx, raw)
}
func CheckURL(ctx context.Context, raw string) error { return (&Guard{}).CheckURL(ctx, raw) }

// SourceRedirectPolicy matches reqwest redirect behavior for an explicitly
// unguarded host client, including intentional loopback/self-call targets.
// It is a redirect policy only; it grants no URL/dial authority of its own.
func SourceRedirectPolicy(req *http.Request, via []*http.Request) error {
	return sourceRedirectPolicy(req, via, false)
}
func GuardedRedirectPolicy(req *http.Request, via []*http.Request) error {
	return sourceRedirectPolicy(req, via, true)
}
func sourceRedirectPolicy(req *http.Request, via []*http.Request, guardLiteral bool) error {
	// net/http resolves Location references before this callback using RFC3986.
	// Resolve the untouched header again with WHATWG, as source tower-http does,
	// so special-scheme backslashes cannot masquerade as a same-host path.
	if req.Response != nil && req.Response.Request != nil && req.Response.Request.URL != nil {
		raw := req.Response.Header.Get("Location")
		if raw != "" {
			parsed, err := whatwg.ParseRef(req.Response.Request.URL.String(), raw)
			if err != nil {
				if !guardLiteral {
					return reject("invalid redirect URL: %v", urlParseFailure(err))
				}
				return http.ErrUseLastResponse
			}
			canonical, err := parseURL(parsed.Href(false))
			if err != nil {
				if !guardLiteral {
					return reject("invalid redirect URL: %v", err)
				}
				return http.ErrUseLastResponse
			}
			previousHost := req.URL.Host
			req.URL = canonical
			if req.Host == "" || req.Host == previousHost {
				req.Host = canonical.Host
			}
		}
	}
	// The source custom guard counts the initial request; reqwest plain
	// Limited excludes it and permits ten redirects (eleven requests).
	if (guardLiteral && len(via) >= MaxRedirects) || (!guardLiteral && len(via) > MaxRedirects) {
		return reject("too many redirects")
	}
	if !guardLiteral && (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return reject("URL scheme is not allowed")
	}
	if guardLiteral && !CheckURLLiteral(req.URL) {
		return http.ErrUseLastResponse
	}
	// reqwest strips sensitive headers across any scheme/host/port boundary,
	// including child domains, and keeps them absent on later return hops.
	previous := req.URL
	for i := len(via) - 1; i >= 0; i-- {
		if !sameOrigin(previous, via[i].URL) {
			for _, header := range []string{"Authorization", "Cookie", "Cookie2", "Proxy-Authorization", "Www-Authenticate"} {
				req.Header.Del(header)
			}
			break
		}
		previous = via[i].URL
	}
	return nil
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	ca, ea := parseURL(a.String())
	cb, eb := parseURL(b.String())
	if ea != nil || eb != nil {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		switch u.Scheme {
		case "http", "ws":
			return "80"
		case "https", "wss":
			return "443"
		}
		return ""
	}
	return ca.Scheme == cb.Scheme && ca.Hostname() == cb.Hostname() && port(ca) == port(cb)
}

// RedirectPolicy additionally resolves redirect names. Use when connecting via
// a separate transport which has no guarded resolver. Failure stops following.
func (g *Guard) RedirectPolicy() func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if err := GuardedRedirectPolicy(req, via); err != nil {
			return err
		}
		if err := g.CheckURL(req.Context(), req.URL.String()); err != nil {
			return http.ErrUseLastResponse
		}
		return nil
	}
}
func RedirectPolicy() func(*http.Request, []*http.Request) error { return (&Guard{}).RedirectPolicy() }

// NewClient checks literals on initial requests as well as redirects and vets
// every DNS result at actual connect time. The original URL/Host is retained
// for HTTP authority and TLS SNI while the dialer receives a numeric address.
// Environment and configured proxies follow the source client behavior. A
// numeric proxy address bypasses DNS vetting; a hostname proxy is resolved and
// vetted. When a proxy resolves the destination itself, callers still need the
// source preflight CheckURL and cannot assume end-to-end target DNS pinning.
func (g *Guard) NewClient() *http.Client {
	return g.NewClientWithOptions(ClientOptions{})
}

// ClientOptions configures a source-authorized per-request client deviation.
// Its zero value preserves certificate verification. It does not alter URL,
// resolver, proxy or redirect policy.
type ClientOptions struct {
	// PreserveSignedURLBytes validates/canonicalizes only routing authority and
	// retains the caller's signed target and Host bytes. It grants no local access.
	PreserveSignedURLBytes bool
	// DisableCompression preserves encoded artifacts and signed empty encoding
	// headers instead of net/http adding gzip and transparently decoding bodies.
	DisableCompression bool
	// HTTP2Implementation is a per-client explicit candidate selection; zero
	// preserves the standard library. It exposes no mutable transport callback.
	HTTP2Implementation HTTP2Implementation
	// PreserveEmptyUserAgent is an explicit source API-client wire policy.
	PreserveEmptyUserAgent bool
	// SkipTLSVerification matches the API client's explicit verify_ssl=false.
	// Callers must not infer this opt-out from a failed verified TLS request.
	SkipTLSVerification bool
	// ConnectionPool installs a caller-owned pool over a narrow, observed,
	// destination-bound connection factory. The outer URL/proxy guard remains.
	ConnectionPool func(ClientConnFactory) http.RoundTripper
}

// NewClientWithOptions retains the complete guarded transport while allowing
// the API client's explicit TLS certificate verification setting. TLS remains
// in use and the original hostname remains the SNI and HTTP authority.
func (g *Guard) NewClientWithOptions(options ClientOptions) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if options.DisableCompression {
		tr.DisableCompression = true
	}
	if options.SkipTLSVerification {
		if tr.TLSClientConfig == nil {
			tr.TLSClientConfig = &tls.Config{}
		} else {
			tr.TLSClientConfig = tr.TLSClientConfig.Clone()
		}
		tr.TLSClientConfig.InsecureSkipVerify = true // explicit source API setting
	}
	proxy := EnvironmentProxy(os.LookupEnv)
	if g != nil && g.Proxy != nil {
		proxy = g.Proxy
	}
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		if decision, ok := req.Context().Value(proxyContextKey{}).(proxyDecision); ok {
			if decision.url != nil && isSOCKS(decision.url.Scheme) {
				return nil, nil
			}
			return decision.url, nil
		}
		return proxy(req)
	}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if decision, ok := ctx.Value(proxyContextKey{}).(proxyDecision); ok && decision.url != nil {
			if isSOCKS(decision.url.Scheme) {
				// Transport intentionally detaches its dial context to permit reuse.
				// SOCKS establishment is still part of the caller's request;
				// use that context until the tunnel handshake finishes.
				handshakeCtx := ctx
				if decision.requestContext != nil {
					handshakeCtx = decision.requestContext
				}
				return g.dialSOCKS(handshakeCtx, network, address, decision.url)
			}
			return g.dialAddress(ctx, network, address, true)
		}
		return g.dialAddress(ctx, network, address, false)
	}

	var inner http.RoundTripper = tr
	if err := configureHTTP2(tr, options.HTTP2Implementation, options.PreserveEmptyUserAgent); err != nil {
		inner = connectionFactoryErrorTransport{err: err}
	} else if options.ConnectionPool != nil {
		inner = options.ConnectionPool(makeClientConnFactory(tr, true))
		if inner == nil {
			inner = failedPoolTransport{}
		}
	}
	return &http.Client{Transport: &guardedTransport{base: tr, inner: inner, proxy: proxy, preserveSignedURLBytes: options.PreserveSignedURLBytes}, CheckRedirect: GuardedRedirectPolicy}
}

type proxyContextKey struct{}
type proxyDecision struct {
	url            *url.URL
	requestContext context.Context
}
type guardedTransport struct {
	preserveSignedURLBytes bool
	base                   *http.Transport
	inner                  http.RoundTripper
	proxy                  func(*http.Request) (*url.URL, error)
}

func (t *guardedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	validationURL := req.URL
	if t.preserveSignedURLBytes && req.URL != nil {
		authority := *req.URL
		authority.Path = ""
		authority.RawPath = ""
		authority.RawQuery = ""
		authority.ForceQuery = false
		authority.Fragment = ""
		authority.RawFragment = ""
		validationURL = &authority
	}
	if !CheckURLLiteral(validationURL) {
		return nil, reject("blocked address or url scheme (SSRF guard)")
	}
	// Ordinary requests retain complete WHATWG normalization. Signed requests
	// validate routing authority separately from their opaque signed target.
	canonical, err := parseURL(validationURL.String())
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.URL = canonical
	if t.preserveSignedURLBytes {
		canonical.Path = req.URL.Path
		canonical.RawPath = req.URL.RawPath
		canonical.RawQuery = req.URL.RawQuery
		canonical.ForceQuery = req.URL.ForceQuery
		canonical.Fragment = req.URL.Fragment
		canonical.RawFragment = req.URL.RawFragment
		clone.Host = req.Host
		if clone.Host == "" {
			clone.Host = req.URL.Host
		}
	} else if req.Host == "" || req.Host == req.URL.Host {
		clone.Host = canonical.Host
	}
	req = clone

	proxy, err := t.proxy(req)
	if err != nil {
		return nil, err
	}
	clone = req.Clone(context.WithValue(req.Context(), proxyContextKey{}, proxyDecision{url: proxy, requestContext: req.Context()}))
	if t.inner != nil {
		return t.inner.RoundTrip(clone)
	}
	return t.base.RoundTrip(clone)
}
func (t *guardedTransport) CloseIdleConnections() {
	if closer, ok := t.inner.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
	t.base.CloseIdleConnections()
}
func NewClient() *http.Client { return (&Guard{}).NewClient() }
