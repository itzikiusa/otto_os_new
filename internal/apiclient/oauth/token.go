package oauth

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"strconv"
	"strings"
	"unicode/utf8"
)

type TokenRequest struct {
	Grant          string `json:"grant"`
	TokenURL       string `json:"token_url"`
	ClientID       string `json:"client_id"`
	ClientSecret   any    `json:"client_secret"`
	Scope          string `json:"scope"`
	Username       string `json:"username"`
	Password       any    `json:"password"`
	RefreshToken   any    `json:"refresh_token"`
	ConfirmNewHost bool   `json:"confirm_new_host"`
}

func (TokenRequest) String() string { return "OAuthTokenRequest(<redacted>)" }
func (s *Service) Token(parent context.Context, wid string, user identity.User, agent bool, in TokenRequest) (any, error) {
	ctx, release, e := s.admit(parent)
	if e != nil {
		return nil, e
	}
	defer release()
	if e = s.roles.Check(ctx, user, wid, auth.Editor); e != nil {
		return nil, e
	}
	if host := s.repo.UnboundOAuthSecretHost(ctx, wid, in.TokenURL, in.ClientSecret, in.Password, in.RefreshToken); host != nil && (agent || !in.ConfirmNewHost) {
		how := "re-send with confirm_new_host:true"
		if agent {
			how = "a person must send it from the Otto UI (agent credentials cannot confirm)"
		}
		return nil, core.Error{Kind: core.Conflict, Detail: "needs_confirm=new_host: a stored secret would be sent to host '" + *host + "', which it is not bound to; " + how}
	}
	secret, e := s.repo.ResolveOAuthMarker(ctx, wid, in.ClientSecret, "client_secret", s.secrets)
	if e != nil {
		return nil, e
	}
	password, e := s.repo.ResolveOAuthMarker(ctx, wid, in.Password, "password", s.secrets)
	if e != nil {
		return nil, e
	}
	refresh, e := s.repo.ResolveOAuthMarker(ctx, wid, in.RefreshToken, "refresh_token", s.secrets)
	if e != nil {
		return nil, e
	}
	pairs := [][2]string{}
	switch in.Grant {
	case "client_credentials":
		pairs = append(pairs, [2]string{"grant_type", "client_credentials"})
	case "password":
		pairs = append(pairs, [2]string{"grant_type", "password"}, [2]string{"username", in.Username}, [2]string{"password", password})
	case "refresh_token":
		pairs = append(pairs, [2]string{"grant_type", "refresh_token"}, [2]string{"refresh_token", refresh})
	default:
		return nil, invalid("unsupported grant: " + in.Grant)
	}
	for _, p := range [][2]string{{"scope", in.Scope}, {"client_id", in.ClientID}, {"client_secret", secret}} {
		if p[1] != "" {
			pairs = append(pairs, p)
		}
	}
	local := s.repo.OAuthAllowsLocal(ctx, wid)
	u, port, e := s.checkTokenURLSchemeAndLiteral(in.TokenURL, local)
	if e != nil {
		return nil, invalid(e.Error())
	}
	var localAddrs []netip.Addr
	if !local {
		if e = s.guard.CheckURL(ctx, in.TokenURL); e != nil {
			return nil, invalid(e.Error())
		}
	} else {
		localAddrs, e = s.resolveAllowLocalToken(ctx, u, port)
		if e != nil {
			return nil, invalid(e.Error())
		}
	}
	reqCtx, cancel := context.WithTimeout(ctx, TokenTimeout)
	defer cancel()
	req, e := http.NewRequestWithContext(reqCtx, "POST", u.String(), strings.NewReader(encodeForm(pairs)))
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: withoutURL(e).Error()}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Otto-ApiClient/1.0")
	var client *http.Client
	if local {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DisableCompression = true
		proxyFn := netguard.EnvironmentProxy(os.LookupEnv)
		if s.guard.Proxy != nil {
			proxyFn = s.guard.Proxy
		}
		proxyURL, proxyErr := proxyFn(req)
		if proxyErr != nil {
			return nil, core.Error{Kind: core.Upstream, Detail: withoutURL(proxyErr).Error()}
		}
		if proxyURL != nil {
			tr.Proxy = http.ProxyURL(proxyURL)
		} else {
			tr.Proxy = nil
			dial := (&net.Dialer{}).DialContext
			if s.guard.DialContext != nil {
				dial = s.guard.DialContext
			}
			portStr := strconv.Itoa(int(port))
			tr.DialContext = func(dialCtx context.Context, network, address string) (net.Conn, error) {
				var last error
				for _, ip := range localAddrs {
					conn, dialErr := dial(dialCtx, network, net.JoinHostPort(ip.String(), portStr))
					if dialErr == nil {
						return conn, nil
					}
					last = dialErr
				}
				return nil, last
			}
		}
		client = &http.Client{Transport: tr}
	} else {
		client = s.guard.NewClientWithOptions(netguard.ClientOptions{DisableCompression: true})
	}
	client.CheckRedirect = noRedirect
	client.Timeout = TokenTimeout
	defer closeClient(client)
	scrubValues := oauthScrubValues(secret, password, refresh)
	resp, e := client.Do(req)
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: apiclient.ScrubString(directTransportError(e), scrubValues)}
	}
	defer resp.Body.Close()
	raw := make([]byte, 0)
	buf := make([]byte, 32*1024)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			available := DirectBodyLimit + 1 - len(raw)
			if n > available {
				n = available
			}
			raw = append(raw, buf[:n]...)
			if len(raw) > DirectBodyLimit {
				break
			}
		}
		if err != nil {
			break
		}
	}
	text := rustutf8.Lossy(raw)
	parsed, _ := orderedjson.Decode([]byte(text))
	_, present := valueMember(parsed, "access_token")
	if resp.StatusCode >= 400 || !present {
		msg := ErrorMessage(resp.StatusCode, parsed, text)
		msg = apiclient.ScrubString(msg, scrubValues)
		return nil, core.Error{Kind: core.Upstream, Detail: msg}
	}
	return parsed, nil
}
func valueMember(v any, k string) (any, bool) {
	switch o := v.(type) {
	case *orderedjson.Object:
		return o.Get(k)
	case map[string]any:
		v, ok := o[k]
		return v, ok
	}
	return nil, false
}
func ErrorMessage(status int, parsed any, text string) string {
	v, present := valueMember(parsed, "error_description")
	if !present {
		v, _ = valueMember(parsed, "error")
	}
	if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	excerpt := strings.TrimSpace(text)
	cut := len(excerpt) > 300
	if cut {
		n := 300
		for n > 0 && !utf8.ValidString(excerpt[:n]) {
			n--
		}
		excerpt = excerpt[:n] + "…"
	}
	if status < 400 {
		return "token endpoint returned " + strconv.Itoa(status) + " without an access_token: " + excerpt
	}
	return "token endpoint returned " + strconv.Itoa(status) + ": " + excerpt
}
func directTransportError(e error) string {
	if errors.Is(e, context.DeadlineExceeded) {
		return "request timed out after 30s"
	}
	return withoutURL(e).Error()
}
