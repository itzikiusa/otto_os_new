package httphead

import (
	"encoding/base64"
	"net"
	"net/netip"
	"sync"
	"time"
)

const (
	maxIdleConnections = 8
	idleTimeout        = 30 * time.Second
)

type poolKey struct {
	address netip.AddrPort
	scope   [32]byte
}

func newPoolKey(address netip.AddrPort, scope string) (poolKey, bool) {
	key := poolKey{address: address}
	if !supportsIdleReuse || len(scope) != base64.StdEncoding.EncodedLen(len(key.scope)) {
		return key, false
	}
	size, err := base64.StdEncoding.Strict().Decode(key.scope[:], []byte(scope))
	return key, err == nil && size == len(key.scope)
}

type idleConnection struct {
	conn  net.Conn
	since time.Time
	timer *time.Timer
}

type connectionPool struct {
	mu   sync.Mutex
	idle map[poolKey]*idleConnection
}

func (p *connectionPool) take(key poolKey) net.Conn {
	p.mu.Lock()
	idle := p.idle[key]
	if idle != nil {
		delete(p.idle, key)
		idle.timer.Stop()
	}
	p.mu.Unlock()
	if idle == nil {
		return nil
	}
	if time.Since(idle.since) >= idleTimeout || !idleSocketClean(idle.conn) {
		_ = idle.conn.Close()
		return nil
	}
	return idle.conn
}

func (p *connectionPool) put(key poolKey, conn net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.idle == nil {
		p.idle = make(map[poolKey]*idleConnection)
	}
	prev := p.idle[key]
	if prev != nil {
		prev.timer.Stop()
		_ = prev.conn.Close()
	} else if len(p.idle) == maxIdleConnections {
		var oldestKey poolKey
		var oldest *idleConnection
		for k, idle := range p.idle {
			if oldest == nil || idle.since.Before(oldest.since) {
				oldestKey, oldest = k, idle
			}
		}
		p.discard(oldestKey, oldest)
	}
	idle := &idleConnection{conn: conn, since: time.Now()}
	idle.timer = time.AfterFunc(idleTimeout, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.idle[key] == idle {
			p.discard(key, idle)
		}
	})
	p.idle[key] = idle
}

// discard requires mu. The timer is stopped before a connection leaves idle.
func (p *connectionPool) discard(key poolKey, idle *idleConnection) {
	delete(p.idle, key)
	idle.timer.Stop()
	_ = idle.conn.Close()
}

func (p *connectionPool) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, idle := range p.idle {
		p.discard(key, idle)
	}
}
