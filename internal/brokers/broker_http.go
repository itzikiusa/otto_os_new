package brokers

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	xproxy "golang.org/x/net/proxy"
	"net"
	"net/http"
	"net/url"
	"otto/internal/core"
	"otto/internal/netguard"
	"time"
)

// Registry and metrics use the same source guarded/direct versus explicit
// SOCKS transport construction, while retaining their own deadlines and caches.
func newBrokerHTTPClient(skipTLSVerify bool, socksProxy *string, timeout time.Duration, label string) (*http.Client, error) {
	viaTunnel := socksProxy != nil
	var client *http.Client
	if viaTunnel {
		proxyURL, err := netguard.ParseURL(*socksProxy)
		if err != nil {
			return nil, core.Error{Kind: core.Internal, Detail: label + " socks proxy: " + err.Error()}
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		// The source workspace disables reqwest defaults and enables no gzip,
		// brotli, zstd or deflate feature for these clients.
		transport.DisableCompression = true
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: skipTLSVerify}
		if proxyURL.Scheme == "socks5" || proxyURL.Scheme == "socks5h" {
			dialer, err := xproxy.FromURL(proxyURL, &net.Dialer{})
			if err != nil {
				return nil, core.Error{Kind: core.Internal, Detail: label + " socks proxy: " + err.Error()}
			}
			contextDialer, ok := dialer.(xproxy.ContextDialer)
			if !ok {
				return nil, core.Error{Kind: core.Internal, Detail: label + " socks proxy: context dialer unavailable"}
			}
			transport.Proxy = nil
			transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				if requestCtx, ok := ctx.Value(registryRequestContextKey{}).(context.Context); ok {
					ctx = requestCtx
				}
				return contextDialer.DialContext(ctx, network, address)
			}
			client = &http.Client{Transport: registrySOCKSTransport{transport}}
		} else {
			transport.Proxy = http.ProxyURL(proxyURL)
			client = &http.Client{Transport: transport}
		}
		// Source uses the DNS-checking redirect policy for tunneled clients.
		// The initial private target exception does not extend to redirect hops.
		client.CheckRedirect = netguard.RedirectPolicy()
	} else {
		client = (&netguard.Guard{}).NewClientWithOptions(netguard.ClientOptions{SkipTLSVerification: skipTLSVerify, DisableCompression: true})
	}
	client.Timeout = timeout

	return client, nil
}

type registryRequestContextKey struct{}
type registrySOCKSTransport struct{ transport *http.Transport }

func (t registrySOCKSTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return t.transport.RoundTrip(request.WithContext(context.WithValue(request.Context(), registryRequestContextKey{}, request.Context())))
}
func (t registrySOCKSTransport) CloseIdleConnections() { t.transport.CloseIdleConnections() }

func brokerRequest(ctx context.Context, client *http.Client, auth *registryAuth, method, target string, body []byte, label string) (*http.Response, error) {
	parsed, err := netguard.ParseURL(target)
	if err != nil {
		return nil, brokerSourceHTTPError(label, "builder error", "")
	}
	request, err := http.NewRequestWithContext(ctx, method, parsed.String(), bytes.NewReader(body))
	if err != nil {
		return nil, brokerSourceHTTPError(label, "builder error", parsed.String())
	}
	request.Header.Set("Accept", "*/*")
	request.Header.Set("User-Agent", "")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if auth != nil {
		password := ""
		if auth.password != nil {
			password = *auth.password
		}
		request.SetBasicAuth(auth.username, password)
	}
	response, err := client.Do(request)
	if err != nil {
		kind, urlText := "error sending request", parsed.String()
		var requestError *url.Error
		if errors.As(err, &requestError) && requestError.URL != "" {
			urlText = requestError.URL
		}
		var policyError *netguard.Error
		if errors.As(err, &policyError) && policyError.Message == "too many redirects" {
			kind = "error following redirect"
			if response != nil {
				urlText = registryResponseURL(response)
			}
		}
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		return nil, brokerSourceHTTPError(label, kind, urlText)
	}
	return response, nil
}

func brokerSourceHTTPError(label, kind, target string) error {
	message := label + ": " + kind
	if target != "" {
		message += " for url (" + target + ")"
	}
	return core.Error{Kind: core.Upstream, Detail: message}
}
