package grpcclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/url"
	"otto/internal/dbdrivers/tlsroots"
	"otto/internal/netguard"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Options struct {
	Guard       *netguard.Guard
	SystemRoots func() (*x509.CertPool, error)
}
type channelEntry struct {
	conn    *rpcConn
	timer   *time.Timer
	refs    int
	retired bool
	used    time.Time
}
type Engine struct {
	dialContext                 func(context.Context, string, string) (net.Conn, error)
	options                     Options
	pools                       *ttl[*descriptorPool]
	compiles                    atomic.Uint64
	mu                          sync.Mutex
	channels                    map[string]*channelEntry
	closed                      bool
	ctx                         context.Context
	cancel                      context.CancelFunc
	active                      sync.WaitGroup
	callTimeout, reflectTimeout time.Duration
	// Owned per engine; production always starts with the standard deadline context.
	reflectionDeadline func(context.Context, time.Duration) (context.Context, context.CancelFunc)
}

func New(o Options) (*Engine, error) {
	if o.Guard == nil {
		o.Guard = &netguard.Guard{}
	}
	if o.SystemRoots == nil {
		o.SystemRoots = x509.SystemCertPool
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Engine{options: o, pools: newTTL[*descriptorPool](5*time.Minute, 32), channels: map[string]*channelEntry{}, ctx: ctx, cancel: cancel, callTimeout: 60 * time.Second, reflectTimeout: 20 * time.Second, reflectionDeadline: context.WithTimeout}, nil
}
func (e *Engine) operation(parent context.Context) (context.Context, func(), error) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, nil, upstream("gRPC engine is closed")
	}
	e.active.Add(1)
	e.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(e.ctx, cancel)
	return ctx, func() { stop(); cancel(); e.active.Done() }, nil
}
func (e *Engine) Close() error {
	e.mu.Lock()
	if !e.closed {
		e.closed = true
		e.cancel()
		for key, c := range e.channels {
			delete(e.channels, key)
			e.retireLocked(c)
		}
	}
	e.mu.Unlock()
	e.active.Wait()
	return nil
}
func (e *Engine) retireLocked(c *channelEntry) {
	c.retired = true
	if c.timer != nil {
		c.timer.Stop()
	}
	if c.refs == 0 {
		c.conn.Close()
	}
}
func (e *Engine) forget(url string, local bool) {
	key := fmt.Sprintf("%t\n%s", local, url)
	e.mu.Lock()
	if c := e.channels[key]; c != nil {
		delete(e.channels, key)
		e.retireLocked(c)
	}
	e.mu.Unlock()
}
func (e *Engine) channel(ctx context.Context, raw string, local bool) (*rpcConn, func(), error) {
	key := fmt.Sprintf("%t\n%s", local, raw)
	e.mu.Lock()
	for oldKey, c := range e.channels {
		if time.Since(c.used) >= 2*time.Minute {
			delete(e.channels, oldKey)
			e.retireLocked(c)
		}
	}
	var reconnectPlan *endpointPlan
	if c := e.channels[key]; c != nil && (c.conn.cc.State().Closed || c.conn.cc.State().Closing) {
		// Tonic's Reconnect reuses the vetted endpoint before a later request.
		plan := c.conn.plan
		reconnectPlan = &plan
		delete(e.channels, key)
		e.retireLocked(c)
	}
	if c := e.channels[key]; c != nil {
		c.refs++
		c.used = time.Now()
		if c.timer != nil {
			c.timer.Stop()
		}
		e.mu.Unlock()
		return c.conn, func() { e.release(key, c) }, nil
	}
	e.mu.Unlock()
	var conn *rpcConn
	var err error
	if reconnectPlan != nil {
		conn, err = e.dialPlan(ctx, *reconnectPlan)
	} else {
		conn, err = e.dial(ctx, raw, local)
	}
	if err != nil {
		return nil, nil, err
	}
	c := &channelEntry{conn: conn, refs: 1, used: time.Now()}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		conn.Close()
		return nil, nil, upstream("gRPC engine is closed")
	}
	if old := e.channels[key]; old != nil {
		e.retireLocked(old)
	}
	if len(e.channels) >= 32 {
		oldkey := ""
		var oldest *channelEntry
		for k, x := range e.channels {
			if oldest == nil || x.used.Before(oldest.used) {
				oldkey = k
				oldest = x
			}
		}
		delete(e.channels, oldkey)
		e.retireLocked(oldest)
	}
	e.channels[key] = c
	e.mu.Unlock()
	return conn, func() { e.release(key, c) }, nil
}
func (e *Engine) release(key string, c *channelEntry) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c.refs--
	if c.retired {
		if c.refs == 0 {
			c.conn.Close()
		}
		return
	}
	if c.timer != nil {
		c.timer.Stop()
	}
	c.timer = time.AfterFunc(2*time.Minute-time.Since(c.used), func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.channels[key] == c && c.refs == 0 && time.Since(c.used) >= 2*time.Minute {
			delete(e.channels, key)
			e.retireLocked(c)
		}
	})
}
func (e *Engine) dial(ctx context.Context, raw string, local bool) (*rpcConn, error) {
	plan, err := e.endpoint(ctx, raw, local)
	if err != nil {
		return nil, err
	}
	return e.dialPlan(ctx, plan)
}
func (e *Engine) dialPlan(ctx context.Context, plan endpointPlan) (*rpcConn, error) {
	var err error
	connectCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var rawConn net.Conn
	if e.dialContext != nil {
		rawConn, err = e.dialContext(connectCtx, "tcp", plan.Address)
	} else {
		rawConn, err = (&net.Dialer{}).DialContext(connectCtx, "tcp", plan.Address)
	}
	if err != nil {
		if connectCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			return nil, upstream("connection timed out")
		}
		return nil, upstream("connect failed: " + err.Error())
	}
	if plan.TLS {
		cfg, cfgErr := e.tlsConfig(plan.ServerName)
		if cfgErr != nil {
			rawConn.Close()
			return nil, cfgErr
		}
		secured := tls.Client(rawConn, cfg)
		if err = secured.HandshakeContext(connectCtx); err != nil {
			rawConn.Close()
			return nil, upstream("connect failed: " + err.Error())
		}
		if secured.ConnectionState().NegotiatedProtocol != "h2" {
			secured.Close()
			return nil, upstream("connect failed: peer did not negotiate h2")
		}
		rawConn = secured
	}
	conn, err := newRPCConn(rawConn, plan)
	if err != nil {
		rawConn.Close()
		return nil, upstream("connect failed: " + err.Error())
	}
	return conn, nil
}

func (e *Engine) tlsConfig(host string) (*tls.Config, error) {
	pool, err := e.options.SystemRoots()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	} else {
		pool = pool.Clone()
	}
	if err = tlsroots.AppendToPool(pool); err != nil {
		return nil, upstream("tls config: " + err.Error())
	}
	return &tls.Config{RootCAs: pool, ServerName: host, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2"}}, nil
}

type endpointPlan struct {
	Address, Authority, ServerName, Scheme string
	TLS                                    bool
}

func (e *Engine) endpoint(ctx context.Context, raw string, local bool) (endpointPlan, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return endpointPlan{}, invalid("bad url: " + err.Error())
	}
	if u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "\r\n ") {
		return endpointPlan{}, invalid("url has no host")
	}
	tlsOn := u.Scheme == "https" || u.Scheme == "grpcs"
	if u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "grpc" && u.Scheme != "grpcs" {
		return endpointPlan{}, invalid("bad url: unsupported scheme")
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if tlsOn {
			port = "443"
		}
	}
	address := net.JoinHostPort(u.Hostname(), port)
	if !local {
		normalized := *u
		normalized.Scheme = "http"
		if tlsOn {
			normalized.Scheme = "https"
		}
		host, addrs, err := e.options.Guard.ResolveChecked(ctx, normalized.String())
		if err != nil {
			return endpointPlan{}, invalid(err.Error())
		}
		if len(addrs) == 0 {
			return endpointPlan{}, invalid("host " + host + " did not resolve")
		}
		selected := addrs[0]
		for _, a := range addrs {
			if a.Addr().Is4() {
				selected = a
				break
			}
		}
		address = selected.String()
	}
	scheme := "http"
	if tlsOn {
		scheme = "https"
	}
	return endpointPlan{Address: address, Authority: u.Host, ServerName: u.Hostname(), Scheme: scheme, TLS: tlsOn}, nil
}
