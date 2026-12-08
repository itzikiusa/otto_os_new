package k8s

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestListGatewaySingleFlightReuseForgetAndLeaseLifetime(t *testing.T) {
	k, o := privateProxyConfig(t)
	pool := NewListGateways(o)
	defer pool.Close()
	leases := make([]*ProxyLease, 12)
	var wg sync.WaitGroup
	for i := range leases {
		wg.Add(1)
		go func(i int) { defer wg.Done(); leases[i] = pool.Get(context.Background(), "cluster", k) }(i)
	}
	wg.Wait()
	for _, lease := range leases {
		if lease == nil {
			t.Fatal("private proxy start failed")
		}
		if lease.proxy.dir != leases[0].proxy.dir {
			t.Fatal("concurrent callers spawned distinct proxies")
		}
	}
	if pool.Running() != 1 {
		t.Fatal(pool.Running())
	}
	old := leases[0].proxy
	pool.Forget("cluster")
	if pool.Running() != 0 || !old.UsableFor(k) {
		t.Fatal("forget killed a still-borrowed source Arc")
	}
	newer := pool.Get(context.Background(), "cluster", k)
	if newer == nil || newer.proxy.dir == old.dir {
		t.Fatal("forgotten proxy reused")
	}
	defer newer.Close()
	for _, lease := range leases {
		lease.Close()
	}
	if _, e := os.Stat(old.dir); !os.IsNotExist(e) {
		t.Fatal("last lease did not retire old proxy", e)
	}
}
func TestListGatewayFailedStartsRetryAndIdleReap(t *testing.T) {
	k, o := privateProxyConfig(t)
	o.Environment = append(o.Environment, "OTTO_PRIVATE_PROXY_FAIL=1")
	pool := NewListGateways(o)
	defer pool.Close()
	start := time.Now()
	var seconds atomic.Int64
	pool.now = func() time.Time { return start.Add(time.Duration(seconds.Load()) * time.Second) }
	if pool.Get(context.Background(), "cluster", k) != nil {
		t.Fatal("failed child cached as running")
	}
	pool.options.Environment = pool.options.Environment[:len(pool.options.Environment)-1]
	seconds.Store(299)
	if pool.Get(context.Background(), "cluster", k) != nil {
		t.Fatal("start retried inside failure cooldown")
	}
	seconds.Store(300)
	lease := pool.Get(context.Background(), "cluster", k)
	if lease == nil {
		t.Fatal("start not retried at boundary")
	}
	lease.Close()
	if pool.Running() != 1 {
		t.Fatal(pool.Running())
	}
	seconds.Store(419)
	if n := pool.Reap(pool.now()); n != 0 || pool.Running() != 1 {
		t.Fatal(n, pool.Running())
	}
	seconds.Store(420)
	if n := pool.Reap(pool.now()); n != 1 || pool.Running() != 0 {
		t.Fatal(n, pool.Running())
	}
}

func TestListGatewayShutdownJoinsPendingStartupAndClosesActiveLeases(t *testing.T) {
	k, o := privateProxyConfig(t)
	pool := NewListGateways(o)
	lease := pool.Get(context.Background(), "active", k)
	if lease == nil {
		t.Fatal("proxy unavailable")
	}
	dir := lease.proxy.dir
	pool.Close()
	if lease.proxy.UsableFor(k) || pool.Running() != 0 {
		t.Fatal("shutdown retained running process")
	}
	lease.Close()
	pool.Close()
	if _, e := os.Stat(dir); !os.IsNotExist(e) {
		t.Fatal("shutdown retained socket directory", e)
	}
	if pool.Get(context.Background(), "late", k) != nil {
		t.Fatal("shutdown admitted new child")
	}
	k, o = privateProxyConfig(t)
	o.Environment = append(o.Environment, "OTTO_PRIVATE_PROXY_SILENT=1")
	pool = NewListGateways(o)
	defer pool.Close()
	result := make(chan *ProxyLease, 1)
	go func() { result <- pool.Get(context.Background(), "pending", k) }()
	deadline := time.Now().Add(time.Second)
	for {
		entries, e := os.ReadDir(o.TempDir)
		if e != nil {
			t.Fatal(e)
		}
		if len(entries) > 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup never admitted")
		}
		time.Sleep(time.Millisecond)
	}
	closed := make(chan struct{})
	go func() { pool.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not cancel pending readiness")
	}
	if lease := <-result; lease != nil {
		lease.Close()
		t.Fatal("canceled startup returned a lease")
	}
	entries, e := os.ReadDir(o.TempDir)
	if e != nil || len(entries) != 1 {
		t.Fatal("canceled startup retained socket directory", entries, e)
	}
}
