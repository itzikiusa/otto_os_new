package k8s

import (
	"context"
	"otto/internal/core"
	"sync"
	"sync/atomic"
	"time"
)

const ListGatewayIdle = 120 * time.Second
const ListGatewayRetryAfter = 300 * time.Second

type proxyReference struct {
	proxy *KubeProxy
	refs  int
	owner bool
}
type proxySlot struct {
	ref *proxyReference
	at  time.Time
}
type proxyFlight struct {
	lock chan struct{}
	refs int
}

// ProxyLease is the explicit Go counterpart to the source Arc<KubeProxy>.
// Close releases a borrow. Forget/reap retire the cache's reference while
// in-flight borrowers retain the process until their own Close.
type ProxyLease struct {
	proxy  *KubeProxy
	pool   *ListGateways
	ref    *proxyReference
	closed atomic.Bool
}

func (l *ProxyLease) Close() error {
	if l.closed.CompareAndSwap(false, true) {
		l.pool.release(l.ref)
	}
	return nil
}
func (l *ProxyLease) Request(ctx context.Context, method, path string, headers [][2]string, body []byte, timeout time.Duration, cap int) (RawResponse, error) {
	if l.closed.Load() {
		return RawResponse{}, core.Error{Kind: core.Upstream, Detail: "kubectl proxy lease closed"}
	}
	return l.proxy.Request(ctx, method, path, headers, body, timeout, cap)
}

type ListGateways struct {
	mu            sync.Mutex
	slots         map[string]proxySlot
	references    map[*proxyReference]struct{}
	flights       map[string]*proxyFlight
	options       ProxyOptions
	now           func() time.Time
	ctx           context.Context
	cancel        context.CancelFunc
	closed        bool
	reaperStarted bool
	work, reaper  sync.WaitGroup
	closeOnce     sync.Once
}

func NewListGateways(o ProxyOptions) *ListGateways {
	ctx, cancel := context.WithCancel(context.Background())
	return &ListGateways{slots: map[string]proxySlot{}, references: map[*proxyReference]struct{}{}, flights: map[string]*proxyFlight{}, options: o, now: time.Now, ctx: ctx, cancel: cancel}
}
func (p *ListGateways) leaseLocked(ref *proxyReference) *ProxyLease {
	ref.refs++
	return &ProxyLease{proxy: ref.proxy, pool: p, ref: ref}
}
func (p *ListGateways) retireLocked(ref *proxyReference) *KubeProxy {
	if ref == nil || !ref.owner {
		return nil
	}
	ref.owner = false
	ref.refs--
	if ref.refs == 0 {
		delete(p.references, ref)
		return ref.proxy
	}
	return nil
}
func (p *ListGateways) release(ref *proxyReference) {
	p.mu.Lock()
	ref.refs--
	var closeProxy *KubeProxy
	if ref.refs == 0 {
		delete(p.references, ref)
		closeProxy = ref.proxy
	}
	p.mu.Unlock()
	if closeProxy != nil {
		_ = closeProxy.Close()
	}
}
func (p *ListGateways) lookup(cluster string, k *Kubectl) (*ProxyLease, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, true
	}
	slot, ok := p.slots[cluster]
	if !ok {
		return nil, false
	}
	if slot.ref != nil && slot.ref.proxy.UsableFor(k) {
		slot.at = p.now()
		p.slots[cluster] = slot
		return p.leaseLocked(slot.ref), true
	}
	if slot.ref == nil && p.now().Sub(slot.at) < ListGatewayRetryAfter {
		return nil, true
	}
	return nil, false
}
func (p *ListGateways) flight(ctx context.Context, key string) (func(), error) {
	p.mu.Lock()
	if len(p.flights) > 512 {
		for key, f := range p.flights {
			if f.refs == 0 {
				delete(p.flights, key)
			}
		}
	}
	f := p.flights[key]
	if f == nil {
		f = &proxyFlight{lock: make(chan struct{}, 1)}
		p.flights[key] = f
	}
	f.refs++
	p.mu.Unlock()
	releaseRef := func() { p.mu.Lock(); f.refs--; p.mu.Unlock() }
	select {
	case f.lock <- struct{}{}:
		return func() { <-f.lock; releaseRef() }, nil
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	}
}
func (p *ListGateways) Get(ctx context.Context, cluster string, k *Kubectl) *ProxyLease {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.work.Add(1)
	p.mu.Unlock()
	defer p.work.Done()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	defer cancel()
	if lease, hit := p.lookup(cluster, k); hit {
		return lease
	}
	unlock, e := p.flight(ctx, "listgw:"+cluster)
	if e != nil {
		return nil
	}
	defer unlock()
	if lease, hit := p.lookup(cluster, k); hit {
		return lease
	}
	gw, e := StartProxy(ctx, k, ProxyLists, p.options)
	if ctx.Err() != nil {
		if gw != nil {
			_ = gw.Close()
		}
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		if gw != nil {
			_ = gw.Close()
		}
		return nil
	}
	var old *KubeProxy
	if previous, ok := p.slots[cluster]; ok {
		old = p.retireLocked(previous.ref)
	}
	var lease *ProxyLease
	if e != nil {
		p.slots[cluster] = proxySlot{at: p.now()}
	} else {
		ref := &proxyReference{proxy: gw, refs: 1, owner: true}
		p.references[ref] = struct{}{}
		p.slots[cluster] = proxySlot{ref: ref, at: p.now()}
		lease = p.leaseLocked(ref)
		p.startReaperLocked()
	}
	p.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return lease
}
func (p *ListGateways) startReaperLocked() {
	if p.reaperStarted {
		return
	}
	p.reaperStarted = true
	p.reaper.Add(1)
	go func() {
		defer p.reaper.Done()
		ticker := time.NewTicker(ListGatewayIdle / 2)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				p.Reap(p.now())
			case <-p.ctx.Done():
				return
			}
		}
	}()
}
func (p *ListGateways) Running() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, s := range p.slots {
		if s.ref != nil {
			n++
		}
	}
	return n
}
func (p *ListGateways) Reap(now time.Time) int {
	p.mu.Lock()
	stopped := 0
	closeProxies := []*KubeProxy{}
	for id, s := range p.slots {
		limit := ListGatewayRetryAfter
		if s.ref != nil {
			limit = ListGatewayIdle
		}
		if now.Sub(s.at) >= limit {
			delete(p.slots, id)
			if s.ref != nil {
				stopped++
				if gw := p.retireLocked(s.ref); gw != nil {
					closeProxies = append(closeProxies, gw)
				}
			}
		}
	}
	p.mu.Unlock()
	for _, gw := range closeProxies {
		_ = gw.Close()
	}
	return stopped
}
func (p *ListGateways) Forget(cluster string) {
	p.mu.Lock()
	slot := p.slots[cluster]
	delete(p.slots, cluster)
	gw := p.retireLocked(slot.ref)
	p.mu.Unlock()
	if gw != nil {
		_ = gw.Close()
	}
}

// Close is daemon shutdown: unlike ordinary cache eviction, it cancels all
// owned proxies, including outstanding leases, and joins startup/reaper tasks.
func (p *ListGateways) Close() {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.cancel()
		p.mu.Unlock()
		p.work.Wait()
		p.reaper.Wait()
		p.mu.Lock()
		all := make([]*KubeProxy, 0, len(p.references))
		for ref := range p.references {
			all = append(all, ref.proxy)
			if ref.owner {
				ref.owner = false
				ref.refs--
			}
		}
		clear(p.references)
		clear(p.slots)
		p.mu.Unlock()
		for _, gw := range all {
			_ = gw.Close()
		}
	})
}
