package monitor

// Source: monitor/scrape.rs ForwardPool. Reservations count against capacity;
// only an idle forward unused in this cycle can be evicted for a new target.
import (
	"context"
	"net/http"
	"otto/internal/core"
	"otto/internal/k8s"
	"sync"
	"sync/atomic"
	"time"
)

const ForwardPoolMax = 32

type pooledForward struct {
	child    *k8s.Forward
	cancel   context.CancelFunc
	lastUsed time.Time
	epoch    uint64
	busy     bool
}

func (f *pooledForward) close() { f.cancel(); _ = f.child.Close() }

type forwardSlot uint8

const (
	slotPooled forwardSlot = iota
	slotSpawn
	slotOverflow
)

type checkedForward struct {
	kind    forwardSlot
	port    uint16
	retired []*pooledForward
}
type ForwardPool struct {
	mu                sync.Mutex
	entries           map[ScrapeTarget]*pooledForward
	pending           int
	epoch             uint64
	cap               int
	options           k8s.ForwardOptions
	client            *http.Client
	now               func() time.Time
	spawned, overflow atomic.Uint64
	ctx               context.Context
	cancel            context.CancelFunc
	closed            bool
	work              sync.WaitGroup
	closeOnce         sync.Once
}

func NewForwardPool(options k8s.ForwardOptions) *ForwardPool {
	return NewForwardPoolWithCap(ForwardPoolMax, options)
}
func NewForwardPoolWithCap(cap int, options k8s.ForwardOptions) *ForwardPool {
	ctx, cancel := context.WithCancel(context.Background())
	if options.Environment != nil {
		options.Environment = append([]string{}, options.Environment...)
	}
	return &ForwardPool{entries: map[ScrapeTarget]*pooledForward{}, cap: max(cap, 1), options: options, client: newProbeClient(), now: time.Now, ctx: ctx, cancel: cancel}
}
func (p *ForwardPool) Cap() int           { return p.cap }
func (p *ForwardPool) Spawned() uint64    { return p.spawned.Load() }
func (p *ForwardPool) Overflowed() uint64 { return p.overflow.Load() }
func (p *ForwardPool) Len() int           { p.mu.Lock(); defer p.mu.Unlock(); return len(p.entries) }
func (p *ForwardPool) IsEmpty() bool      { return p.Len() == 0 }
func (p *ForwardPool) BeginCycle()        { p.mu.Lock(); p.epoch++; p.mu.Unlock() }
func (p *ForwardPool) Retain(keep func(string, string, uint16) bool) {
	retired := []*pooledForward{}
	p.mu.Lock()
	for k, f := range p.entries {
		if !keep(k.Namespace, k.Pod, k.Port) {
			delete(p.entries, k)
			retired = append(retired, f)
		}
	}
	p.mu.Unlock()
	for _, f := range retired {
		f.close()
	}
}
func (p *ForwardPool) ReapIdle(maxIdle time.Duration) int {
	retired := []*pooledForward{}
	p.mu.Lock()
	for k, f := range p.entries {
		if !f.busy && p.now().Sub(f.lastUsed) >= maxIdle {
			delete(p.entries, k)
			retired = append(retired, f)
		}
	}
	p.mu.Unlock()
	for _, f := range retired {
		f.close()
	}
	return len(retired)
}
func (p *ForwardPool) Clear() { p.Retain(func(string, string, uint16) bool { return false }) }
func (p *ForwardPool) Close() {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.cancel()
		p.mu.Unlock()
		p.Clear()
		p.work.Wait()
		p.client.CloseIdleConnections()
	})
}
func (p *ForwardPool) checkout(key ScrapeTarget) checkedForward {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := checkedForward{}
	if f := p.entries[key]; f != nil {
		if f.busy {
			return checkedForward{kind: slotOverflow}
		}
		if f.child.Alive() {
			f.busy = true
			f.lastUsed = p.now()
			f.epoch = p.epoch
			return checkedForward{kind: slotPooled, port: f.child.Port}
		}
		delete(p.entries, key)
		out.retired = append(out.retired, f)
	}
	if len(p.entries)+p.pending >= p.cap {
		var victim ScrapeTarget
		var oldest *pooledForward
		for k, f := range p.entries {
			if !f.busy && f.epoch < p.epoch && (oldest == nil || f.lastUsed.Before(oldest.lastUsed)) {
				victim = k
				oldest = f
			}
		}
		if oldest == nil {
			out.kind = slotOverflow
			return out
		}
		delete(p.entries, victim)
		out.retired = append(out.retired, oldest)
	}
	p.pending++
	out.kind = slotSpawn
	return out
}
func (p *ForwardPool) localPort(ctx context.Context, k *k8s.Kubectl, target ScrapeTarget) (*uint16, error) {
	slot := p.checkout(target)
	for _, f := range slot.retired {
		f.close()
	}
	switch slot.kind {
	case slotPooled:
		port := slot.port
		return &port, nil
	case slotOverflow:
		return nil, nil
	}
	// The caller owns startup cancellation; once ready the child belongs to the
	// pool lifetime and survives the caller's completed HTTP request/cycle.
	lifetime, cancel := context.WithCancel(p.ctx)
	canceled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { cancel(); close(canceled) })
	child, e := k8s.SpawnForward(lifetime, k, k8s.ForwardTarget{Namespace: target.Namespace, Pod: target.Pod, Port: target.Port}, p.options)
	if !stop() {
		<-canceled
	}
	if e == nil && ctx.Err() != nil {
		e = ctx.Err()
	}
	p.mu.Lock()
	p.pending--
	if e == nil && p.closed {
		e = context.Canceled
	}
	if e != nil {
		p.mu.Unlock()
		cancel()
		if child != nil {
			child.Close()
		}
		return nil, e
	}
	p.spawned.Add(1)
	replaced := p.entries[target]
	p.entries[target] = &pooledForward{child: child, cancel: cancel, lastUsed: p.now(), epoch: p.epoch, busy: true}
	p.mu.Unlock()
	// Rust HashMap::insert drops a concurrently replaced Forward immediately.
	if replaced != nil {
		replaced.close()
	}
	port := child.Port
	return &port, nil
}
func (p *ForwardPool) release(key ScrapeTarget, broken bool) {
	var retired *pooledForward
	p.mu.Lock()
	if f := p.entries[key]; f != nil {
		if broken {
			delete(p.entries, key)
			retired = f
		} else {
			f.busy = false
			f.lastUsed = p.now()
		}
	}
	p.mu.Unlock()
	if retired != nil {
		retired.close()
	}
}
func (p *ForwardPool) Fetch(ctx context.Context, k *k8s.Kubectl, target ScrapeTarget, probes []Probe) ([]ProbeOutcome, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, core.Error{Kind: core.Upstream, Detail: "Kubernetes forward pool closed"}
	}
	p.work.Add(1)
	p.mu.Unlock()
	defer p.work.Done()
	request, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	defer cancel()
	local, e := p.localPort(request, k, target)
	if e != nil {
		return nil, e
	}
	if local == nil {
		p.overflow.Add(1)
		p.spawned.Add(1)
		return fetchForwardWith(request, p.client, k, target, probes, p.options)
	}
	out, broken := getProbeRequests(request, p.client, *local, probes)
	p.release(target, broken)
	return out, nil
}
func FetchPooled(ctx context.Context, k *k8s.Kubectl, gw k8s.Gateway, pool *ForwardPool, used TransportUsed, target ScrapeTarget, probes []Probe, options k8s.ForwardOptions) []ProbeOutcome {
	if used == UsedProxy || pool == nil {
		return FetchVia(ctx, k, gw, used, target, probes, options)
	}
	out, e := pool.Fetch(ctx, k, target, probes)
	if e == nil {
		return out
	}
	out = make([]ProbeOutcome, len(probes))
	for i := range out {
		out[i].Err = core.Error{Kind: core.Upstream, Detail: e.Error()}
	}
	return out
}
