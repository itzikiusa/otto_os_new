package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"otto/internal/config"
	"otto/internal/core"
	"otto/internal/netguard"
)

const jenkinsMaxBody = 32 * 1024 * 1024

func jenkinsReadClients(h *jenkinsReadHost) (*http.Client, *http.Client) {
	// Strict Internet requests reuse the host's DNS-to-numeric-dial guard.
	// This scoped lane uses direct links so proxies cannot bypass that guard.
	strict := (&netguard.Guard{Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}).NewClient()
	strict.CheckRedirect = jenkinsSameOriginRedirect
	local := http.DefaultTransport.(*http.Transport).Clone()
	local.Proxy = nil
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	local.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, rawPort, err := net.SplitHostPort(address)
		port, portErr := strconv.ParseUint(rawPort, 10, 16)
		if err != nil || portErr != nil || port == 0 || !jenkinsNumericLoopback(host) || h.isDaemonPort(uint16(port)) {
			return nil, &netguard.Error{Message: "blocked Jenkins dial"}
		}
		return dialer.DialContext(ctx, network, address)
	}
	return strict, &http.Client{Transport: local, CheckRedirect: jenkinsSameOriginRedirect}
}

func jenkinsSameOriginRedirect(req *http.Request, via []*http.Request) error {
	if err := netguard.SourceRedirectPolicy(req, via); err != nil {
		return err
	}
	initial := via[0].URL
	if req.URL.User != nil || req.URL.Scheme != initial.Scheme || req.URL.Host != initial.Host {
		return http.ErrUseLastResponse
	}
	return nil
}

func jenkinsNumericLoopback(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && !ip.Is4In6() && ip.Zone() == "" && ip.IsLoopback()
}

func (h *jenkinsReadHost) isDaemonPort(port uint16) bool {
	if port == 7700 || port == config.DefaultPort || port == h.primary || port == h.configured {
		return true
	}
	if h.livePort != nil {
		live, ok := h.livePort()
		// A live listener whose bound port is not disclosed cannot be ruled out.
		return ok && (live == 0 || live == port)
	}
	return false
}

type jenkinsReadTarget struct {
	base   *url.URL
	client *http.Client
}

type jenkinsReadCredentials struct {
	username string
	token    string
}

func (h *jenkinsReadHost) fetchJobTree(ctx context.Context, c jenkinsSavedController, q jenkinsTreeQuery) ([]byte, error) {
	remote, err := h.jenkinsReadTarget(c)
	if err != nil {
		return nil, err
	}
	target, err := q.target(remote.base)
	if err != nil {
		return nil, err
	}
	credentials, err := h.jenkinsCredentials(c)
	if err != nil {
		return nil, err
	}
	return remote.get(ctx, target, credentials, "job tree")
}

func jenkinsTargetRefusal() error {
	return core.Error{Kind: core.Invalid, Detail: "saved Jenkins URL is outside the supported direct controller network policy"}
}

func (h *jenkinsReadHost) jenkinsReadTarget(c jenkinsSavedController) (jenkinsReadTarget, error) {
	var remote jenkinsReadTarget
	base, err := netguard.ParseURL(strings.TrimSpace(c.URL))
	if err != nil || base.User != nil || (base.Scheme != "http" && base.Scheme != "https") {
		return remote, jenkinsTargetRefusal()
	}
	if netguard.RequireTLSOrLoopback(base.String()) != nil {
		return remote, jenkinsTargetRefusal()
	}
	base.Fragment, base.RawFragment, base.RawQuery, base.ForceQuery = "", "", "", false
	if !strings.HasSuffix(base.EscapedPath(), "/") {
		base.RawPath = base.EscapedPath() + "/"
		base.Path += "/"
	}
	client := h.strict
	if jenkinsNumericLoopback(base.Hostname()) {
		if !c.AllowPrivate {
			return remote, jenkinsTargetRefusal()
		}
		rawPort := base.Port()
		if rawPort == "" {
			rawPort = "80"
			if base.Scheme == "https" {
				rawPort = "443"
			}
		}
		port, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil || port == 0 || h.isDaemonPort(uint16(port)) {
			return remote, jenkinsTargetRefusal()
		}
		client = h.loopback
	} else if strings.EqualFold(base.Hostname(), "localhost") || !netguard.CheckURLLiteral(base) {
		return remote, jenkinsTargetRefusal()
	}
	return jenkinsReadTarget{base: base, client: client}, nil
}

func (h *jenkinsReadHost) jenkinsCredentials(c jenkinsSavedController) (jenkinsReadCredentials, error) {
	var credentials jenkinsReadCredentials
	missingToken := core.Error{Kind: core.Upstream, Detail: "No API token is stored for this controller. Edit it and paste a token."}
	if c.secretRef == nil || h.secrets == nil {
		return credentials, missingToken
	}
	token, ok, err := h.secrets.Get(*c.secretRef)
	if err != nil {
		return credentials, core.Error{Kind: core.Upstream, Detail: "Couldn't read the API token from the Keychain."}
	}
	if !ok {
		return credentials, missingToken
	}
	return jenkinsReadCredentials{username: c.Username, token: token}, nil
}

func (remote jenkinsReadTarget) startGET(ctx context.Context, target *url.URL, auth jenkinsReadCredentials) (*http.Response, error) {
	return remote.startRead(ctx, http.MethodGet, target, auth)
}

func (remote jenkinsReadTarget) startRead(ctx context.Context, method string, target *url.URL, auth jenkinsReadCredentials) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target.String(), nil)
	if err != nil {
		return nil, jenkinsTargetRefusal()
	}
	req.Header.Set("User-Agent", "Otto-Jenkins/1.0")
	req.SetBasicAuth(auth.username, auth.token)
	reply, err := remote.client.Do(req)
	if err != nil {
		var guardErr *netguard.Error
		if errors.As(err, &guardErr) && strings.Contains(guardErr.Message, "blocked") {
			return nil, jenkinsTargetRefusal()
		}
		return nil, core.Error{Kind: core.Upstream, Detail: "Couldn't reach Jenkins. Check the controller address and connection."}
	}
	return reply, nil
}

func (remote jenkinsReadTarget) get(ctx context.Context, target *url.URL, auth jenkinsReadCredentials, operation string) ([]byte, error) {
	reply, err := remote.startGET(ctx, target, auth)
	if err != nil {
		return nil, err
	}
	defer reply.Body.Close()
	if reply.StatusCode < 200 || reply.StatusCode >= 300 {
		return nil, jenkinsReadUpstreamError(reply.StatusCode, operation)
	}
	return readJenkinsResponseBody(reply.Body, operation)
}

func readJenkinsResponseBody(reader io.Reader, operation string) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, jenkinsMaxBody+1))
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "Couldn't read the Jenkins " + operation + "."}
	}
	if len(body) > jenkinsMaxBody {
		return nil, core.Error{Kind: core.PayloadTooLarge, Detail: "Jenkins answered with more than 32 MiB; Otto reads at most that."}
	}
	return body, nil
}

func jenkinsReadUpstreamError(code int, operation string) error {
	switch code {
	case http.StatusUnauthorized:
		return core.Error{Kind: core.Upstream, Detail: "Jenkins did not accept the API token (HTTP 401). Check the username and saved token."}
	case http.StatusForbidden:
		return core.Error{Kind: core.Upstream, Detail: "The saved Jenkins user lacks permission (HTTP 403)."}
	case http.StatusNotFound:
		return core.Error{Kind: core.NotFound, Detail: "Jenkins has nothing at this job path (HTTP 404)."}
	}
	if code >= 300 && code < 400 {
		return core.Error{Kind: core.Upstream, Detail: "Jenkins redirected the " + operation + " outside the saved controller origin."}
	}
	return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("Jenkins answered the %s with HTTP %d.", operation, code)}
}
