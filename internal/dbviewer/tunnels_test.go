package dbviewer

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
	"otto/internal/sshplan"
)

type ownedTunnelFixture struct {
	closed atomic.Int32
	alive  atomic.Bool
	port   uint16
}

func newOwnedTunnelFixture(port uint16) *ownedTunnelFixture {
	v := &ownedTunnelFixture{port: port}
	v.alive.Store(true)
	return v
}
func (t *ownedTunnelFixture) LocalHost() string { return "127.0.0.1" }
func (t *ownedTunnelFixture) LocalPort() uint16 { return t.port }
func (t *ownedTunnelFixture) IsAlive() bool     { return t.alive.Load() }
func (t *ownedTunnelFixture) Close() error      { t.closed.Add(1); t.alive.Store(false); return nil }
func TestTunnelRetiredCacheOwnershipPreservesBorrowedOperation(t *testing.T) {
	now := time.Unix(1, 0)
	native := newOwnedTunnelFixture(12345)
	pool := newTunnelCache(func(context.Context, sshplan.TunnelConfig, model.Config) (databaseTunnel, error) { return native, nil }, func() time.Time { return now })
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Redis, Host: "db.fixture", Port: 6379})
	cfg.Lifecycle = model.NewLifecycle()
	ssh := sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}
	first := mustValue(pool.get(context.Background(), "c", ssh, cfg))
	second := mustValue(pool.get(context.Background(), "c", ssh, cfg))
	if first.tunnel() != second.tunnel() {
		t.Fatal("no cache reuse")
	}
	now = now.Add(31 * time.Minute)
	if n := pool.reapIdle(); n != 1 {
		t.Fatal(n)
	}
	if native.closed.Load() != 0 {
		t.Fatal("idle eviction killed active query tunnel")
	}
	first.release()
	if native.closed.Load() != 0 {
		t.Fatal("another query still holds tunnel")
	}
	second.release()
	if native.closed.Load() != 1 {
		t.Fatal("last lease did not close")
	}
	second.release()
	if native.closed.Load() != 1 {
		t.Fatal("double lease release")
	}
}
func TestTunnelFingerprintSeparatesEndpointAndMongoSOCKSConfiguration(t *testing.T) {
	var mu sync.Mutex
	var created []*ownedTunnelFixture
	pool := newTunnelCache(func(_ context.Context, _ sshplan.TunnelConfig, cfg model.Config) (databaseTunnel, error) {
		mu.Lock()
		defer mu.Unlock()
		v := newOwnedTunnelFixture(uint16(10000 + len(created)))
		created = append(created, v)
		return v, nil
	}, time.Now)
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Redis, Host: "db.fixture", Port: 6379})
	cfg.Lifecycle = model.NewLifecycle()
	ssh := sshplan.TunnelConfig{Host: "jump.fixture", Port: 22, User: "fixture"}
	a := mustValue(pool.get(context.Background(), "c", ssh, cfg))
	cfg.Host = "changed.fixture"
	b := mustValue(pool.get(context.Background(), "c", ssh, cfg))
	if a.tunnel() == b.tunnel() || created[0].closed.Load() != 0 {
		t.Fatal("fingerprint reused changed endpoint or destroyed held old lease")
	}
	a.release()
	if created[0].closed.Load() != 1 {
		t.Fatal("superseded owner leaked")
	}
	captured := pool.detachConnection("c")
	if len(captured) != 1 {
		t.Fatal(len(captured))
	}
	for _, v := range captured {
		v.retire()
	}
	if created[1].closed.Load() != 0 {
		t.Fatal("detach killed borrowed lease")
	}
	b.release()
	if created[1].closed.Load() != 1 {
		t.Fatal("detached tunnel retained")
	}
}
func TestTunnelPendingInitRetirementDiscardsUnpublishedNativeChild(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	native := newOwnedTunnelFixture(10001)
	pool := newTunnelCache(func(ctx context.Context, _ sshplan.TunnelConfig, _ model.Config) (databaseTunnel, error) {
		close(entered)
		<-release
		return native, nil
	}, time.Now)
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Mongodb, Host: "db.fixture", Port: 27017})
	cfg.Lifecycle = model.NewLifecycle()
	done := make(chan error, 1)
	go func() {
		lease, e := pool.get(context.Background(), "c", sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, cfg)
		if lease != nil {
			lease.release()
		}
		done <- e
	}()
	<-entered
	cfg.Lifecycle.Retire()
	for _, v := range pool.detachConnection("c") {
		v.retire()
	}
	close(release)
	assertErrorKind(t, <-done, core.Conflict, "Connection closed")
	if native.closed.Load() != 1 {
		t.Fatal("unpublished child leaked", native.closed.Load())
	}
}
