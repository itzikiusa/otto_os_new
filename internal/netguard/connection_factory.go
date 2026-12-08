package netguard

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync"
	"sync/atomic"
)

// ClientConnection owns a single established connection. Its pool must Close
// Conn when retired. WrittenBytes counts wire writes after establishment, frozen
// at the first underlying Write error including that call's actual n. This
// excludes subsequent TLS close-notify cleanup; TLS control writes before an
// error can still conservatively overcount HTTP delivery. Use only under
// exclusive HTTP/1 ownership; multiplexed HTTP/2 needs protocol-level evidence.
// A custom TLS dialer can bypass raw observation; then WrittenBytes returns
// MaxUint64 (unknown delivery), never evidence that a retry is safe. Its TLS
// protocol is unknown unless the custom dialer emits TLSHandshakeDone.
// UnknownWrittenBytes means observation was bypassed. Pools must not infer
// zero delivery by comparing two equal unknown observations.
const UnknownWrittenBytes uint64 = ^uint64(0)

type ClientConnection struct {
	Conn               *http.ClientConn
	WrittenBytes       func() uint64
	NegotiatedProtocol string
}

// ClientConnFactory binds a real request's canonical origin and actual selected
// proxy to an opaque key and destination-bound dial. It exposes no mutable
// guarded transport or caller-selected replacement dial address.
type ClientConnFactory func(*http.Request) (key string, dial func(context.Context) (ClientConnection, error), err error)

type wireObservation struct {
	mu        sync.Mutex
	written   uint64
	failed    bool
	installed bool
}
type observationKey struct{}
type observedConn struct {
	net.Conn
	observation *wireObservation
}

func (c *observedConn) Write(data []byte) (int, error) {
	// Close deliberately does not acquire this lock: cancellation must interrupt
	// a blocked underlying Write without waiting for its observation lock.
	c.observation.mu.Lock()
	defer c.observation.mu.Unlock()
	n, err := c.Conn.Write(data)
	if !c.observation.failed {
		if n > 0 {
			c.observation.written += uint64(n)
		}
		if err != nil {
			c.observation.failed = true
		}
	}
	return n, err
}
func (o *wireObservation) bytes() uint64 { o.mu.Lock(); defer o.mu.Unlock(); return o.written }

// NewClientConnFactory is explicitly unguarded: it clones a caller-owned
// transport for an already authorized local/tunnel client. It never retrieves
// or exposes Guard's private transport. Construction does not mutate the caller.
// A nil transport returns a factory that fails safely when used.
func NewClientConnFactory(ownedTransport *http.Transport) ClientConnFactory {
	return NewClientConnFactoryWithOptions(ownedTransport, ConnectionFactoryOptions{})
}

// NewClientConnFactoryWithOptions applies explicit protocol selection only after
// cloning the caller-owned transport; protocol registrations are private.
func NewClientConnFactoryWithOptions(ownedTransport *http.Transport, options ConnectionFactoryOptions) ClientConnFactory {
	if ownedTransport == nil {
		return failedConnectionFactory(fmt.Errorf("nil caller-owned HTTP transport"))
	}
	clone := cloneTransportConfig(ownedTransport)
	if err := configureHTTP2(clone, options.HTTP2Implementation, options.PreserveEmptyUserAgent); err != nil {
		return failedConnectionFactory(err)
	}
	return makeClientConnFactory(clone, false)
}
func makeClientConnFactory(base *http.Transport, guarded bool) ClientConnFactory {
	originalDial := base.DialContext
	if originalDial == nil && base.Dial != nil {
		legacyDial := base.Dial
		originalDial = func(ctx context.Context, network, address string) (net.Conn, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return legacyDial(network, address)
		}
	}
	if originalDial == nil {
		originalDial = (&net.Dialer{}).DialContext
	}
	base.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := originalDial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		if observation, ok := ctx.Value(observationKey{}).(*wireObservation); ok {
			observation.mu.Lock()
			observation.installed = true
			observation.mu.Unlock()
			return &observedConn{Conn: conn, observation: observation}, nil
		}
		return conn, nil
	}
	originalProxy := base.Proxy
	base.Proxy = func(request *http.Request) (*url.URL, error) {
		if selected, ok := request.Context().Value(proxyContextKey{}).(proxyDecision); ok {
			if guarded && selected.url != nil && isSOCKS(selected.url.Scheme) {
				return nil, nil
			}
			return selected.url, nil
		}
		if originalProxy != nil {
			return originalProxy(request)
		}
		return nil, nil
	}
	return func(request *http.Request) (string, func(context.Context) (ClientConnection, error), error) {
		if request == nil || request.URL == nil {
			return "", nil, fmt.Errorf("HTTP connection factory requires a request URL")
		}
		if request.URL.Scheme != "http" && request.URL.Scheme != "https" {
			return "", nil, fmt.Errorf("net/http: invalid scheme %q", request.URL.Scheme)
		}
		var proxy *url.URL
		if selected, ok := request.Context().Value(proxyContextKey{}).(proxyDecision); ok {
			proxy = selected.url
		} else {
			if guarded {
				return "", nil, fmt.Errorf("guarded connection factory requires prepared request")
			}
			if originalProxy != nil {
				var err error
				proxy, err = originalProxy(request)
				if err != nil {
					return "", nil, err
				}
			}
		}
		if proxy != nil {
			copy := *proxy
			proxy = &copy
		}
		scheme := request.URL.Scheme
		port := request.URL.Port()
		if port == "" {
			if scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		address := net.JoinHostPort(request.URL.Hostname(), port)
		identity := scheme + "\x00" + address + "\x00direct"
		if proxy != nil {
			identity = scheme + "\x00" + address + "\x00proxy\x00" + proxy.String()
		}
		digest := sha256.Sum256([]byte(identity))
		key := hex.EncodeToString(digest[:])
		dial := func(ctx context.Context) (ClientConnection, error) {
			if ctx == nil {
				return ClientConnection{}, fmt.Errorf("HTTP connection factory requires context")
			}
			if err := ctx.Err(); err != nil {
				return ClientConnection{}, err
			}
			observation := &wireObservation{}
			var negotiated atomic.Pointer[string]
			traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{TLSHandshakeDone: func(state tls.ConnectionState, err error) {
				if err == nil {
					protocol := state.NegotiatedProtocol
					negotiated.Store(&protocol)
				}
			}})
			traced = context.WithValue(traced, proxyContextKey{}, proxyDecision{url: proxy, requestContext: traced})
			traced = context.WithValue(traced, observationKey{}, observation)
			conn, err := base.NewClientConn(traced, scheme, address)
			if err != nil {
				return ClientConnection{}, err
			}
			baseline := observation.bytes()
			observation.mu.Lock()
			installed := observation.installed
			observation.mu.Unlock()
			protocol := ""
			if value := negotiated.Load(); value != nil {
				protocol = *value
			}
			return ClientConnection{Conn: conn, WrittenBytes: func() uint64 {
				if !installed {
					return UnknownWrittenBytes
				}
				return observation.bytes() - baseline
			}, NegotiatedProtocol: protocol}, nil
		}
		return key, dial, nil
	}
}

type failedPoolTransport struct{}

func (failedPoolTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("HTTP connection pool factory returned nil transport")
}
