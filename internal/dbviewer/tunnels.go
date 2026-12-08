package dbviewer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"otto/internal/dbdrivers/model"
	"otto/internal/sshplan"
	"otto/internal/sshruntime"
)

const tunnelIdleTTL = 30 * time.Minute

type databaseTunnel interface {
	LocalHost() string
	LocalPort() uint16
	IsAlive() bool
	Close() error
}
type tunnelOpener func(context.Context, sshplan.TunnelConfig, model.Config) (databaseTunnel, error)

func nativeTunnelOpener(options sshruntime.Options) tunnelOpener {
	return func(ctx context.Context, ssh sshplan.TunnelConfig, cfg model.Config) (databaseTunnel, error) {
		if cfg.Engine == model.Mongodb {
			return sshruntime.OpenSOCKS(ctx, ssh, options)
		}
		return sshruntime.Open(ctx, ssh, cfg.Host, cfg.Port, options)
	}
}

type cachedTunnel struct {
	mu       sync.Mutex
	native   databaseTunnel
	refs     int
	retired  bool
	lastUsed time.Time
}

func newCachedTunnel(native databaseTunnel, now time.Time) *cachedTunnel {
	return &cachedTunnel{native: native, refs: 1, lastUsed: now}
}
func (v *cachedTunnel) usable() bool {
	v.mu.Lock()
	ok := !v.retired && v.native.IsAlive()
	v.mu.Unlock()
	if !ok {
		v.retire()
	}
	return ok
}
func (v *cachedTunnel) borrow(now time.Time) *tunnelLease {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.retired || !v.native.IsAlive() {
		return nil
	}
	v.refs++
	v.lastUsed = now
	return &tunnelLease{owner: v}
}
func (v *cachedTunnel) retire() {
	v.mu.Lock()
	if v.retired {
		v.mu.Unlock()
		return
	}
	v.retired = true
	v.refs--
	closeNow := v.refs == 0
	v.mu.Unlock()
	if closeNow {
		_ = v.native.Close()
	}
}
func (v *cachedTunnel) release() {
	v.mu.Lock()
	v.refs--
	closeNow := v.refs == 0
	v.mu.Unlock()
	if closeNow {
		_ = v.native.Close()
	}
}
func (v *cachedTunnel) idle(now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return now.Sub(v.lastUsed) > tunnelIdleTTL
}

type tunnelLease struct {
	owner *cachedTunnel
	once  sync.Once
}

func (l *tunnelLease) tunnel() databaseTunnel { return l.owner.native }
func (l *tunnelLease) release() {
	if l != nil {
		l.once.Do(l.owner.release)
	}
}

type tunnelCache struct {
	cache *model.ResourceCache[*cachedTunnel]
	open  tunnelOpener
	now   func() time.Time
}

func newTunnelCache(open tunnelOpener, now func() time.Time) *tunnelCache {
	if open == nil {
		open = nativeTunnelOpener(sshruntime.Options{})
	}
	if now == nil {
		now = time.Now
	}
	return &tunnelCache{cache: model.NewResourceCache(func(v *cachedTunnel) { v.retire() }), open: open, now: now}
}
func tunnelKey(connection string, ssh sshplan.TunnelConfig, cfg model.Config) string {
	// This is an in-memory identity, never serialized or logged. It includes
	// every SSH field plus native destination/engine, before local rewriting.
	raw, _ := json.Marshal(struct {
		SSH    sshplan.TunnelConfig
		Engine model.Engine
		Host   string
		Port   uint16
	}{ssh, cfg.Engine, cfg.Host, cfg.Port})
	sum := sha256.Sum256(raw)
	return connection + "\x00" + hex.EncodeToString(sum[:])
}
func (p *tunnelCache) get(ctx context.Context, connection string, ssh sshplan.TunnelConfig, cfg model.Config) (*tunnelLease, error) {
	if e := cfg.Check(); e != nil {
		return nil, e
	}
	p.reapIdle()
	key := tunnelKey(connection, ssh, cfg)
	prefix := connection + "\x00"
	for _, v := range p.cache.RemoveWhere(func(old string) bool { return strings.HasPrefix(old, prefix) && old != key }) {
		v.retire()
	}
	for {
		v, e := p.cache.GetOrTryInit(ctx, key, cfg.Lifecycle, func(v *cachedTunnel) bool { return v.usable() }, func(run context.Context) (*cachedTunnel, error) {
			native, e := p.open(run, ssh, cfg)
			if e != nil {
				return nil, e
			}
			return newCachedTunnel(native, p.now()), nil
		})
		if e != nil {
			return nil, e
		}
		if lease := v.borrow(p.now()); lease != nil {
			return lease, nil
		}
		// Retirement can win after cache return but before borrowing. No native DB
		// operation has started; retry admission with the captured lifecycle fenced.
		if e := cfg.Check(); e != nil {
			return nil, e
		}
		if e := ctx.Err(); e != nil {
			return nil, e
		}
	}
}
func (p *tunnelCache) detachConnection(connection string) []*cachedTunnel {
	prefix := connection + "\x00"
	return p.cache.RemoveWhere(func(key string) bool { return strings.HasPrefix(key, prefix) })
}
func (p *tunnelCache) reapIdle() int {
	now := p.now()
	values := p.cache.RemoveReadyWhere(func(_ string, v *cachedTunnel) bool { return v.idle(now) })
	for _, v := range values {
		v.retire()
	}
	return len(values)
}

// clone retains an already-owned tunnel even after its cache ownership retired.
// It is used only while the source lease is held, e.g. a running native call.
func (l *tunnelLease) clone() *tunnelLease {
	if l == nil {
		return nil
	}
	v := l.owner
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.refs == 0 {
		return nil
	}
	v.refs++
	return &tunnelLease{owner: v}
}
