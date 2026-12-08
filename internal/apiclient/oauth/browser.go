package oauth

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"strconv"
	"strings"
	"time"
)

func invalid(s string) error                { return core.Error{Kind: core.Invalid, Detail: s} }
func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }
func (s *Service) Start(parent context.Context, wid string, user identity.User, requestID string) (StartResponse, error) {
	ctx, release, e := s.admit(parent)
	if e != nil {
		return StartResponse{}, e
	}
	defer release()
	if e = s.roles.Check(ctx, user, wid, auth.Editor); e != nil {
		return StartResponse{}, e
	}
	snapshot, e := s.repo.SnapshotOAuthCredentials(ctx, wid, requestID, s.secrets)
	if e != nil {
		return StartResponse{}, e
	}
	a, ok := snapshot.Request.Auth.(map[string]any)
	if !ok || a["type"] != "oauth2" || a["grant"] != "authorization_code" {
		return StartResponse{}, invalid("Save an OAuth authorization-code request first.")
	}
	authorizationURL, tokenURL := str(a, "authorization_url"), str(a, "token_url")
	for _, endpoint := range []string{authorizationURL, tokenURL} {
		if e = netguard.RequireTLSOrLoopback(endpoint); e != nil {
			return StartResponse{}, invalid(e.Error())
		}
	}
	u, e := netguard.ParseURL(authorizationURL)
	if e != nil {
		return StartResponse{}, invalid("Invalid authorization URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return StartResponse{}, invalid("Authorization URL must use HTTP or HTTPS")
	}
	local := s.repo.OAuthAllowsLocal(ctx, wid)
	if _, _, e = s.checkTokenURLSchemeAndLiteral(tokenURL, local); e != nil {
		return StartResponse{}, invalid(e.Error())
	}
	if !local {
		if e = s.guard.CheckURL(ctx, tokenURL); e != nil {
			return StartResponse{}, invalid(e.Error())
		}
	}
	if str(a, "client_id") == "" {
		return StartResponse{}, invalid("Client ID is required")
	}
	state, e := randomToken()
	if e != nil {
		return StartResponse{}, e
	}
	verifier, e := randomToken()
	if e != nil {
		return StartResponse{}, e
	}
	redirectURI := strings.TrimRight(s.baseURL, "/") + "/api/v1/api-client/oauth2/callback"
	pairs := [][2]string{}
	reserved := map[string]bool{"response_type": true, "client_id": true, "redirect_uri": true, "state": true, "code_challenge": true, "code_challenge_method": true, "scope": true}
	for _, p := range formPairs(u.RawQuery) {
		if !reserved[p[0]] {
			pairs = append(pairs, p)
		}
	}
	pairs = append(pairs, [2]string{"response_type", "code"}, [2]string{"client_id", str(a, "client_id")}, [2]string{"redirect_uri", redirectURI}, [2]string{"state", state}, [2]string{"code_challenge", Challenge(verifier)}, [2]string{"code_challenge_method", "S256"})
	if scope := str(a, "scope"); scope != "" {
		pairs = append(pairs, [2]string{"scope", scope})
	}
	u.RawQuery = encodeForm(pairs)
	u.ForceQuery = true
	u.Fragment = ""
	u.RawFragment = ""
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || ctx.Err() != nil {
		return StartResponse{}, core.Error{Kind: core.Upstream, Detail: "OAuth service is closed"}
	}
	s.purgeLocked()
	if len(s.flows) >= FlowLimit {
		return StartResponse{}, invalid("Too many pending authorizations. Retry after an existing flow finishes.")
	}
	s.flows[state] = &flow{wid: wid, actorID: user.ID, snapshot: snapshot, verifier: verifier, redirectURI: redirectURI, created: time.Now(), status: "pending"}
	return StartResponse{state, u.String(), redirectURI, 600}, nil
}
func (s *Service) Status(parent context.Context, wid string, user identity.User, id string) (FlowStatus, error) {
	ctx, release, e := s.admit(parent)
	if e != nil {
		return FlowStatus{}, e
	}
	defer release()
	if e = s.roles.Check(ctx, user, wid, auth.Editor); e != nil {
		return FlowStatus{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.flows[id]
	if f == nil || f.wid != wid || f.actorID != user.ID || time.Since(f.created) >= FlowTTL {
		return FlowStatus{}, core.Error{Kind: core.NotFound, Detail: "OAuth flow expired"}
	}
	var errCopy *string
	if f.error != nil {
		v := *f.error
		errCopy = &v
	}
	return FlowStatus{f.status, errCopy, f.snapshot.Request.ID}, nil
}

// BeginCallback owns the exchange independently of the browser request. Its
// bounded result channel remains sendable after a disconnected receiver leaves.
func (s *Service) BeginCallback(state string, code, providerError *string) (<-chan bool, bool) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, false
	}
	s.purgeLocked()
	f := s.flows[state]
	if f == nil || f.status != "pending" {
		s.mu.Unlock()
		return nil, false
	}
	f.status = "exchanging"
	owned := *f
	s.jobs.Add(1)
	s.mu.Unlock()
	var c, p *string
	if code != nil {
		v := *code
		c = &v
	}
	if providerError != nil {
		v := *providerError
		p = &v
	}
	done := make(chan bool, 1)
	go func() {
		defer s.jobs.Done()
		var e error
		if p != nil {
			e = errors.New("Authorization was declined by the provider.")
		} else if c != nil {
			e = s.exchange(s.ctx, &owned, *c)
		} else {
			e = errors.New("Provider returned no authorization code.")
		}
		success := e == nil
		s.mu.Lock()
		if current := s.flows[state]; current != nil {
			if success {
				current.status = "completed"
				current.error = nil
			} else {
				current.status = "failed"
				codeVal := ""
				if c != nil {
					codeVal = *c
				}
				message := apiclient.ScrubString(e.Error(), oauthScrubValues(owned.verifier, codeVal))
				current.error = &message
			}
			current.verifier = ""
		}
		s.mu.Unlock()
		done <- success
		close(done)
	}()
	return done, true
}
func (s *Service) exchange(parent context.Context, f *flow, code string) error {
	if e := s.authorizeActor(parent, f); e != nil {
		return e
	}
	a, e := s.repo.ResolveOAuthCredentials(parent, f.snapshot, s.secrets)
	if e != nil {
		return e
	}
	tokenURL := str(a, "token_url")
	local := s.repo.OAuthAllowsLocal(parent, f.wid)
	if !local {
		if e = s.guard.CheckURL(parent, tokenURL); e != nil {
			return e
		}
	}
	pairs := [][2]string{{"grant_type", "authorization_code"}, {"code", code}, {"redirect_uri", f.redirectURI}, {"client_id", str(a, "client_id")}, {"code_verifier", f.verifier}}
	secret := str(a, "client_secret")
	if secret != "" {
		pairs = append(pairs, [2]string{"client_secret", secret})
	}
	scrub := oauthScrubValues(secret, code, f.verifier)
	scrubErr := func(err error) error {
		return errors.New(apiclient.ScrubString(withoutURL(err).Error(), scrub))
	}
	if e = netguard.RequireTLSOrLoopback(tokenURL); e != nil {
		return e
	}
	u, e := netguard.ParseURL(tokenURL)
	if e != nil {
		return errors.New("Invalid token URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("Token endpoint must use HTTP or HTTPS")
	}
	if u.Hostname() == "" {
		return errors.New("Token URL needs a host")
	}
	portNum, e := urlPort(u)
	if e != nil {
		return errors.New("Invalid token port")
	}
	if local {
		if _, _, e = s.checkTokenURLSchemeAndLiteral(tokenURL, true); e != nil {
			return e
		}
	}
	port := strconv.Itoa(int(portNum))
	addrs, e := s.lookup(parent, u.Hostname())
	if e != nil {
		return errors.New("Token endpoint DNS lookup failed")
	}
	if len(addrs) == 0 {
		return errors.New("Token endpoint resolves to a blocked address")
	}
	for _, ip := range addrs {
		if s.isBlockedTokenIP(ip, portNum, local) {
			return errors.New("Token endpoint resolves to a blocked address")
		}
	}
	ctx, cancel := context.WithTimeout(parent, TokenTimeout)
	defer cancel()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableCompression = true
	tr.Proxy = nil
	dial := (&net.Dialer{}).DialContext
	if s.guard.DialContext != nil {
		dial = s.guard.DialContext
	}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		var last error
		for _, ip := range addrs {
			conn, e := dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if e == nil {
				return conn, nil
			}
			last = e
		}
		return nil, last
	}
	client := &http.Client{Transport: tr, Timeout: TokenTimeout, CheckRedirect: noRedirect}
	defer closeClient(client)
	req, e := http.NewRequestWithContext(ctx, "POST", u.String(), strings.NewReader(encodeForm(pairs)))
	if e != nil {
		return scrubErr(e)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "")
	req.Header.Set("Accept", "*/*")
	resp, e := client.Do(req)
	if e != nil {
		return scrubErr(e)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("Token endpoint returned HTTP " + statusDisplay(resp.StatusCode))
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, BrowserBodyLimit+1))
	if e != nil {
		return scrubErr(e)
	}
	if len(raw) > BrowserBodyLimit {
		return errors.New("Token response exceeds 1 MiB")
	}
	token, e := orderedjson.Decode(raw)
	if e != nil {
		return errors.New("Token endpoint returned invalid JSON")
	}
	obj, ok := token.(*orderedjson.Object)
	if !ok {
		return errors.New("Token endpoint returned no access token")
	}
	get := func(k string) any { v, _ := obj.Get(k); return v }
	access, ok := get("access_token").(string)
	if !ok || access == "" {
		return errors.New("Token endpoint returned no access token")
	}
	kind := "Bearer"
	if v, ok := get("token_type").(string); ok {
		kind = v
	}
	var refresh *string
	if v, ok := get("refresh_token").(string); ok {
		refresh = &v
	}
	return s.repo.CommitOAuthTokensAuthorized(parent, f.snapshot, s.secrets, apiclient.OAuthTokenSet{AccessToken: access, TokenType: kind, RefreshToken: refresh}, func(ctx context.Context) error { return s.authorizeActor(ctx, f) })
}
func (s *Service) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, e := netip.ParseAddr(host); e == nil {
		return []netip.Addr{ip}, nil
	}
	resolver := s.guard.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return resolver.LookupNetIP(ctx, "ip", host)
}
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
func withoutURL(e error) error {
	var u *url.Error
	if errors.As(e, &u) {
		return errors.New(u.Err.Error())
	}
	return e
}
func encodeForm(pairs [][2]string) string {
	out := []string{}
	for _, p := range pairs {
		out = append(out, formEncode(p[0])+"="+formEncode(p[1]))
	}
	return strings.Join(out, "&")
}
func formEncode(s string) string {
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '*' || c == '-' || c == '.' || c == '_':
			out.WriteByte(c)
		case c == ' ':
			out.WriteByte('+')
		default:
			out.WriteByte('%')
			out.WriteByte(hex[c>>4])
			out.WriteByte(hex[c&15])
		}
	}
	return out.String()
}
func formPairs(raw string) [][2]string {
	pairs := [][2]string{}
	for _, p := range strings.Split(raw, "&") {
		if p == "" {
			continue
		}
		k, v, _ := strings.Cut(p, "=")
		pairs = append(pairs, [2]string{formDecode(k), formDecode(v)})
	}
	return pairs
}
func formDecode(s string) string {
	out := []byte{}
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			out = append(out, ' ')
		} else if s[i] == '%' && i+2 < len(s) {
			n, e := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if e == nil {
				out = append(out, byte(n))
				i += 2
			} else {
				out = append(out, s[i])
			}
		} else {
			out = append(out, s[i])
		}
	}
	return rustutf8.Lossy(out)
}

func statusDisplay(code int) string {
	reason := http.StatusText(code)
	switch code {
	case 413:
		reason = "Payload Too Large"
	case 414:
		reason = "URI Too Long"
	case 416:
		reason = "Range Not Satisfiable"
	}
	if reason == "" {
		reason = "<unknown status code>"
	}
	return strconv.Itoa(code) + " " + reason
}
