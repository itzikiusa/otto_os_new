package k8s

import (
	"context"
	"time"
)

const PodGatewayIdle = 600 * time.Second

// Only reference/lifecycle bookkeeping is shared with the list pool. Pod HTTP
// has neither a failed-start cooldown nor per-cluster singleflight. Concurrent
// starts are allowed; insertion keeps the first usable winner and kills losers.
type PodGateways struct{ *ListGateways }

func NewPodGateways(options ProxyOptions) *PodGateways { return &PodGateways{NewListGateways(options)} }
func (p *PodGateways) startPodReaperLocked() {
	if p.reaperStarted {
		return
	}
	p.reaperStarted = true
	p.reaper.Add(1)
	go func() {
		defer p.reaper.Done()
		ticker := time.NewTicker(PodGatewayIdle / 4)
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
func (p *PodGateways) Reap(now time.Time) int {
	p.mu.Lock()
	var retired []*KubeProxy
	count := 0
	for id, slot := range p.slots {
		if now.Sub(slot.at) >= PodGatewayIdle {
			delete(p.slots, id)
			count++
			if gw := p.retireLocked(slot.ref); gw != nil {
				retired = append(retired, gw)
			}
		}
	}
	p.mu.Unlock()
	for _, gw := range retired {
		gw.Close()
	}
	return count
}
func (p *PodGateways) Get(ctx context.Context, cluster string, k *Kubectl) *ProxyLease {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.work.Add(1)
	p.startPodReaperLocked()
	p.mu.Unlock()
	defer p.work.Done()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	defer cancel()
	p.Reap(p.now())
	p.mu.Lock()
	slot, ok := p.slots[cluster]
	if ok && slot.ref.proxy.UsableFor(k) {
		slot.at = p.now()
		p.slots[cluster] = slot
		lease := p.leaseLocked(slot.ref)
		p.mu.Unlock()
		return lease
	}
	delete(p.slots, cluster)
	old := p.retireLocked(slot.ref)
	p.mu.Unlock()
	if old != nil {
		old.Close()
	}
	gw, err := StartProxy(ctx, k, ProxyMutating, p.options)
	if err != nil {
		return nil
	}
	if ctx.Err() != nil {
		gw.Close()
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		gw.Close()
		return nil
	}
	if slot, ok = p.slots[cluster]; ok && slot.ref.proxy.UsableFor(k) {
		slot.at = p.now()
		p.slots[cluster] = slot
		lease := p.leaseLocked(slot.ref)
		p.mu.Unlock()
		gw.Close()
		return lease
	}
	old = p.retireLocked(slot.ref)
	ref := &proxyReference{proxy: gw, refs: 1, owner: true}
	p.references[ref] = struct{}{}
	p.slots[cluster] = proxySlot{ref: ref, at: p.now()}
	lease := p.leaseLocked(ref)
	p.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return lease
}
