package apiclient

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"otto/internal/connectionaccess"
	"otto/internal/sshruntime"
	"otto/internal/state"
)

const apiTunnelIdleTTL = 600 * time.Second

var errTunnelsClosed = errors.New("API SSH tunnel service is closed")

// Tunnels owns the source API's bastion-keyed native SOCKS cache. Authority and
// Store are borrowed; native OpenSOCKS retains its existing sole Wait owner.
// Cache retirement deliberately preserves admitted request leases (the approved
// correction to the source eviction race), never an unowned child or raw PID.
type Tunnels struct {
	ctx       context.Context
	cancel    context.CancelFunc
	store     *state.Store
	authority *connectionaccess.Service
	options   sshruntime.Options
	now       func() time.Time
	mu        sync.Mutex
	closing   bool
	cache     map[string]*apiTunnelEntry
	opens     sync.WaitGroup
	leases    sync.WaitGroup
	once      sync.Once
}
type apiTunnelEntry struct {
	native  *sshruntime.Tunnel
	used    time.Time
	refs    int
	retired bool
}
type TunnelLease struct {
	owner  *Tunnels
	entry  *apiTunnelEntry
	ctx    context.Context
	finish func()
	once   sync.Once
}

func NewTunnels(parent context.Context, store *state.Store, authority *connectionaccess.Service, options sshruntime.Options) (*Tunnels, error) {
	if parent == nil || store == nil || authority == nil || !authority.UsesStore(store) {
		return nil, errors.New("API SSH tunnels require lifetime and authority over the same Store")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	return &Tunnels{ctx: ctx, cancel: cancel, store: store, authority: authority, options: options, now: time.Now, cache: map[string]*apiTunnelEntry{}}, nil
}
func (t *Tunnels) UsesStore(store *state.Store) bool {
	return t != nil && t.store == store && t.authority.UsesStore(store)
}
func (l *TunnelLease) Context() context.Context { return l.ctx }
func (l *TunnelLease) ProxyURL() string {
	return fmt.Sprintf("socks5h://127.0.0.1:%d", l.entry.native.LocalPort())
}
func (l *TunnelLease) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		l.finish()
		t := l.owner
		t.mu.Lock()
		l.entry.refs--
		closeNow := l.entry.refs == 0
		t.mu.Unlock()
		if closeNow {
			_ = l.entry.native.Close()
		}
		t.leases.Done()
	})
}

// retireLocked returns a native child only when the cache was its last owner.
func (t *Tunnels) retireLocked(entry *apiTunnelEntry) *sshruntime.Tunnel {
	if entry.retired {
		return nil
	}
	entry.retired = true
	entry.refs--
	if entry.refs == 0 {
		return entry.native
	}
	return nil
}
func closeAPITunnels(children []*sshruntime.Tunnel) {
	for _, child := range children {
		_ = child.Close()
	}
}
func (t *Tunnels) leaseLocked(entry *apiTunnelEntry, ctx context.Context, finish func()) *TunnelLease {
	entry.refs++
	t.leases.Add(1)
	return &TunnelLease{owner: t, entry: entry, ctx: ctx, finish: finish}
}

func (t *Tunnels) Acquire(parent context.Context, workspace, id, actor string) (*TunnelLease, error) {
	t.mu.Lock()
	if t.closing || t.ctx.Err() != nil {
		t.mu.Unlock()
		return nil, errTunnelsClosed
	}
	t.opens.Add(1)
	t.mu.Unlock()
	defer t.opens.Done()
	ctx, cancel := context.WithCancel(parent)
	joined := make(chan struct{})
	stop := context.AfterFunc(t.ctx, func() { defer close(joined); cancel() })
	finish := func() {
		if !stop() {
			<-joined
		}
		cancel()
	}
	transferred := false
	defer func() {
		if !transferred {
			finish()
		}
	}()
	cfg, err := resolveSSHTunnelConfig(ctx, t.store, t.authority, workspace, id, actor)
	if err != nil {
		return nil, err
	}
	identity := ""
	if cfg.IdentityFile != nil {
		identity = *cfg.IdentityFile
	}
	key := fmt.Sprintf("%s|%d|%s|%s", cfg.Host, cfg.Port, cfg.User, identity)
	now := t.now()
	var retired []*sshruntime.Tunnel
	t.mu.Lock()
	for oldKey, entry := range t.cache {
		if now.Sub(entry.used) >= apiTunnelIdleTTL || !entry.native.IsAlive() {
			delete(t.cache, oldKey)
			if child := t.retireLocked(entry); child != nil {
				retired = append(retired, child)
			}
		}
	}
	if t.closing || ctx.Err() != nil {
		t.mu.Unlock()
		closeAPITunnels(retired)
		return nil, errTunnelsClosed
	}
	if entry := t.cache[key]; entry != nil {
		entry.used = now
		lease := t.leaseLocked(entry, ctx, finish)
		transferred = true
		t.mu.Unlock()
		closeAPITunnels(retired)
		return lease, nil
	}
	t.mu.Unlock()
	closeAPITunnels(retired)
	native, err := sshruntime.OpenSOCKS(ctx, cfg, t.options)
	if err != nil {
		return nil, fmt.Errorf("SSH tunnel failed: %w", err)
	}
	t.mu.Lock()
	if t.closing || ctx.Err() != nil {
		t.mu.Unlock()
		_ = native.Close()
		return nil, errTunnelsClosed
	}
	// Open occurs outside the lock, as source does. A racing opener replaces the
	// cache entry; the replaced child's admitted leases retain their ownership.
	var replaced *sshruntime.Tunnel
	if old := t.cache[key]; old != nil {
		replaced = t.retireLocked(old)
	}
	entry := &apiTunnelEntry{native: native, used: t.now(), refs: 1}
	t.cache[key] = entry
	lease := t.leaseLocked(entry, ctx, finish)
	transferred = true
	t.mu.Unlock()
	if replaced != nil {
		_ = replaced.Close()
	}
	return lease, nil
}
func (t *Tunnels) Close() error {
	if t == nil {
		return nil
	}
	t.once.Do(func() {
		t.mu.Lock()
		t.closing = true
		t.cancel()
		t.mu.Unlock()
		// No admitted opener can publish a child after this join/snapshot boundary.
		t.opens.Wait()
		var retired []*sshruntime.Tunnel
		t.mu.Lock()
		for key, entry := range t.cache {
			delete(t.cache, key)
			if child := t.retireLocked(entry); child != nil {
				retired = append(retired, child)
			}
		}
		t.mu.Unlock()
		closeAPITunnels(retired)
		t.leases.Wait()
	})
	return nil
}
