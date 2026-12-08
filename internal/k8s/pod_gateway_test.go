package k8s

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"
)

func TestPodGatewaySourceReuseConcurrentLosersAndBorrowLifetime(t *testing.T) {
	k, o := privateProxyConfig(t)
	p := NewPodGateways(o)
	defer p.Close()
	leases := make([]*ProxyLease, 4)
	var wg sync.WaitGroup
	for i := range leases {
		wg.Add(1)
		go func(i int) { defer wg.Done(); leases[i] = p.Get(context.Background(), "cluster", k) }(i)
	}
	wg.Wait()
	for _, lease := range leases {
		if lease == nil || lease.proxy != leases[0].proxy {
			t.Fatal("concurrent winner not reused")
		}
	}
	entries, e := os.ReadDir(o.TempDir)
	if e != nil {
		t.Fatal(e)
	}
	dirs, configs := 0, 0
	for _, entry := range entries {
		if entry.IsDir() {
			dirs++
		} else if entry.Name() == "config" {
			configs++
		} else {
			t.Fatal("unexpected owned fixture artifact", entry.Name())
		}
	}
	if dirs != 1 || configs != 1 {
		t.Fatal("loser process/dir not retired or fixture config changed", dirs, configs)
	}
	held := leases[0].proxy
	p.Forget("cluster")
	if p.Running() != 0 || !held.UsableFor(k) {
		t.Fatal("borrowed source Arc killed")
	}
	for _, lease := range leases {
		lease.Close()
	}
	if _, e := os.Stat(held.dir); !os.IsNotExist(e) {
		t.Fatal("last borrow did not retire", e)
	}
}
func TestPodGatewayNoFailureCooldownAndExactIdleBoundary(t *testing.T) {
	k, o := privateProxyConfig(t)
	o.Environment = append(o.Environment, "OTTO_PRIVATE_PROXY_FAIL=1")
	p := NewPodGateways(o)
	defer p.Close()
	now := time.Now()
	p.now = func() time.Time { return now }
	if p.Get(context.Background(), "failed", k) != nil {
		t.Fatal("failed proxy")
	}
	p.options.Environment = p.options.Environment[:len(p.options.Environment)-1]
	lease := p.Get(context.Background(), "failed", k)
	if lease == nil {
		t.Fatal("pod pool invented failure cooldown")
	}
	lease.Close()
	if p.Reap(now.Add(599*time.Second)) != 0 || p.Running() != 1 {
		t.Fatal("early retirement")
	}
	if p.Reap(now.Add(600*time.Second)) != 1 || p.Running() != 0 {
		t.Fatal("idle boundary")
	}
	lease = p.Get(context.Background(), "shutdown", k)
	if lease == nil {
		t.Fatal("new proxy")
	}
	p.Close()
	if lease.proxy.UsableFor(k) {
		t.Fatal("shutdown retained borrowed child")
	}
	lease.Close()
}
