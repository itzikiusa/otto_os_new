package brokers

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"otto/internal/core"
	"otto/internal/netguard"
	"otto/internal/rustutf8"
)

type metricsClientKey struct {
	skipTLS  bool
	hasProxy bool
	proxy    string
}

// MetricsClients caches transports, never scraped text. A Service owns its
// own instance; the standalone Scrape API retains the source global pool.
type MetricsClients struct {
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	closed     bool
	done       chan struct{}
	operations sync.WaitGroup
	clients    map[metricsClientKey]*http.Client
}

func NewMetricsClients(parent context.Context) *MetricsClients {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	return &MetricsClients{ctx: ctx, cancel: cancel, done: make(chan struct{}), clients: make(map[metricsClientKey]*http.Client)}
}

var globalMetricsClients = NewMetricsClients(context.Background())

func Scrape(ctx context.Context, target string, skipTLS bool, socksProxy *string) (string, error) {
	return globalMetricsClients.Scrape(ctx, target, skipTLS, socksProxy)
}

func (p *MetricsClients) client(skipTLS bool, socksProxy *string) (*http.Client, error) {
	key := metricsClientKey{skipTLS: skipTLS, hasProxy: socksProxy != nil}
	if socksProxy != nil {
		key.proxy = *socksProxy
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, net.ErrClosed
	}
	if client := p.clients[key]; client != nil {
		p.mu.Unlock()
		return client, nil
	}
	p.mu.Unlock()
	client, err := newBrokerHTTPClient(skipTLS, socksProxy, 8*time.Second, "metrics")
	if err != nil {
		return nil, err
	}
	var evicted []*http.Client
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		client.CloseIdleConnections()
		return nil, net.ErrClosed
	}
	if len(p.clients) >= 32 {
		for _, old := range p.clients {
			evicted = append(evicted, old)
		}
		clear(p.clients)
	}
	if existing := p.clients[key]; existing != nil {
		p.mu.Unlock()
		client.CloseIdleConnections()
		return existing, nil
	}
	p.clients[key] = client
	p.mu.Unlock()
	for _, old := range evicted {
		old.CloseIdleConnections()
	}
	return client, nil
}
func (p *MetricsClients) operation(parent context.Context) (context.Context, func(), error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, nil, net.ErrClosed
	}
	p.operations.Add(1)
	p.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(p.ctx, cancel)
	return ctx, func() { stop(); cancel(); p.operations.Done() }, nil
}
func (p *MetricsClients) Scrape(parent context.Context, target string, skipTLS bool, socksProxy *string) (string, error) {
	ctx, done, err := p.operation(parent)
	if err != nil {
		return "", err
	}
	defer done()
	if socksProxy == nil {
		if err = netguard.CheckURL(ctx, target); err != nil {
			return "", core.Error{Kind: core.Forbidden, Detail: "metrics endpoint blocked: " + err.Error()}
		}
	}
	client, err := p.client(skipTLS, socksProxy)
	if err != nil {
		return "", err
	}
	response, err := brokerRequest(ctx, client, nil, http.MethodGet, target, nil, "metrics endpoint")
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", core.Error{Kind: core.Upstream, Detail: "metrics endpoint returned " + registryStatus(response.StatusCode)}
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", brokerSourceHTTPError("metrics endpoint", "error decoding response body", registryResponseURL(response))
	}
	return rustutf8.Lossy(body), nil
}
func (p *MetricsClients) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		<-p.done
		return
	}
	p.closed = true
	p.cancel()
	p.mu.Unlock()
	p.operations.Wait()
	p.mu.Lock()
	clients := p.clients
	p.clients = make(map[metricsClientKey]*http.Client)
	p.mu.Unlock()
	for _, client := range clients {
		client.CloseIdleConnections()
	}
	close(p.done)
}
