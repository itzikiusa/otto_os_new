package mcpstdio

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"time"

	"otto/internal/netguard"
	"otto/internal/sourcehttp"
)

// NewHTTPClient owns a fresh helper pool. The source builder has no connect or
// global timeout,90s idle and15s TCP keepalive; requests state their own budget.
// Source workspace reqwest features omit gzip, so implicit decoding is disabled.
// This host self-call client deliberately permits source loopback destinations.
func NewHTTPClient(ctx context.Context) (*http.Client, func(), error) {
	return newHTTPClient(ctx, os.LookupEnv)
}

// Private injection keeps protocol fixtures isolated from host proxy settings.
func newHTTPClient(ctx context.Context, lookup func(string) (string, bool)) (*http.Client, func(), error) {
	if ctx == nil || lookup == nil {
		return nil, nil, errors.New("MCP HTTP requires context")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	dialer := &net.Dialer{KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 15 * time.Second, Interval: 15 * time.Second, Count: 3}}
	transport := &http.Transport{Proxy: netguard.EnvironmentProxy(lookup), DialContext: dialer.DialContext, ForceAttemptHTTP2: true, DisableCompression: true}
	pool, err := sourcehttp.New(sourcehttp.ConnectionFactory(transport), sourcehttp.Options{IdleTimeout: 90 * time.Second})
	if err != nil {
		return nil, nil, err
	}
	return &http.Client{Transport: helperTransport{pool}, CheckRedirect: netguard.SourceRedirectPolicy}, pool.CloseIdleConnections, nil
}

// reqwest's source default headers include Accept but no User-Agent. The Go
// wire default would otherwise invent a Go-http-client identifier.
type helperTransport struct{ base http.RoundTripper }

func (t helperTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	if clone.Header == nil {
		clone.Header = make(http.Header)
	}
	if _, ok := clone.Header["Accept"]; !ok {
		clone.Header.Set("Accept", "*/*")
	}
	if _, ok := clone.Header["User-Agent"]; !ok {
		clone.Header["User-Agent"] = []string{""}
	}
	return t.base.RoundTrip(clone)
}
func (t helperTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}
