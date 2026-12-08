//go:build !otto_mcp_provider_disabled

package mcp

import (
	"otto/internal/core"
	"sync"
	"time"
)

const clientIdleTTL = 5 * time.Minute
const clientPoolCapacity = 32

type pooledClient struct {
	client    *Client
	hash      string
	lastUsed  time.Time
	borrowers int
	retired   bool
}

// ClientPool retains one reusable admission pool per effective server config.
// Leases model source Arc ownership: removing/replacing a cached entry never
// closes a client still used by an admitted caller. The capacity is deliberately
// soft when every cached entry is borrowed, exactly as in source.
type ClientPool struct {
	mu      sync.Mutex
	entries map[string]*pooledClient
	lastUse map[string]time.Time
	secrets SecretReader
	clock   func() time.Time
	closed  bool
}

func NewClientPool(secrets SecretReader) *ClientPool { return newClientPool(secrets, time.Now) }
func newClientPool(secrets SecretReader, clock func() time.Time) *ClientPool {
	return &ClientPool{entries: map[string]*pooledClient{}, lastUse: map[string]time.Time{}, secrets: secrets, clock: clock}
}

type ClientLease struct {
	pool  *ClientPool
	entry *pooledClient
	once  sync.Once
}

func (l *ClientLease) Client() *Client { return l.entry.client }
func (l *ClientLease) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		l.pool.mu.Lock()
		l.entry.borrowers--
		closeNow := l.entry.retired && l.entry.borrowers == 0
		l.pool.mu.Unlock()
		if closeNow {
			l.entry.client.Close()
		}
	})
}
func (p *ClientPool) Checkout(server ServerDetail) (*ClientLease, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, core.Error{Kind: core.Conflict, Detail: "MCP client pool is closed"}
	}
	p.lastUse[server.ID] = p.clock()
	p.mu.Unlock()
	env, headers, err := ResolveSecrets(server, p.secrets)
	if err != nil {
		return nil, err
	}
	hash := ClientConfigHash(server, env, headers)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, core.Error{Kind: core.Conflict, Detail: "MCP client pool is closed"}
	}
	retired := p.reapLocked()
	entry := p.entries[server.ID]
	if entry == nil || entry.hash != hash {
		if entry != nil {
			entry.retired = true
			if entry.borrowers == 0 {
				retired = append(retired, entry.client)
			}
		}
		if len(p.entries) >= clientPoolCapacity && entry == nil {
			var oldest *pooledClient
			oldestID := ""
			for id, candidate := range p.entries {
				if candidate.borrowers == 0 && (oldest == nil || candidate.lastUsed.Before(oldest.lastUsed)) {
					oldest = candidate
					oldestID = id
				}
			}
			if oldest != nil {
				delete(p.entries, oldestID)
				oldest.retired = true
				retired = append(retired, oldest.client)
			}
		}
		entry = &pooledClient{client: buildPooledClient(server, env, headers), hash: hash}
		p.entries[server.ID] = entry
	}
	entry.lastUsed = p.clock()
	entry.borrowers++
	lease := &ClientLease{pool: p, entry: entry}
	p.mu.Unlock()
	for _, client := range retired {
		client.Close()
	}
	return lease, nil
}
func buildPooledClient(server ServerDetail, secretEnv, secretHeaders map[string]string) *Client {
	overlay := func(plain, secret map[string]string) map[string]string {
		out := make(map[string]string, len(plain)+len(secret))
		for k, v := range plain {
			out[k] = v
		}
		for k, v := range secret {
			out[k] = v
		}
		return out
	}
	if server.Transport == "http" || server.Transport == "sse" {
		url := ""
		if server.URL != nil {
			url = *server.URL
		}
		return NewClient(Transport{Kind: server.Transport, URL: url, Headers: overlay(server.Headers, secretHeaders)})
	}
	return NewClient(Transport{Kind: "stdio", Command: server.Command, Args: server.Args, Env: overlay(server.Env, secretEnv)})
}
func (p *ClientPool) reapLocked() []*Client {
	retired := []*Client{}
	stamp := p.clock()
	for id, entry := range p.entries {
		if entry.borrowers == 0 && stamp.Sub(entry.lastUsed) >= clientIdleTTL {
			delete(p.entries, id)
			entry.retired = true
			retired = append(retired, entry.client)
		}
	}
	return retired
}
func (p *ClientPool) ReapIdle() {
	p.mu.Lock()
	retired := p.reapLocked()
	p.mu.Unlock()
	for _, client := range retired {
		client.Close()
	}
}
func (p *ClientPool) Evict(id string) {
	p.mu.Lock()
	entry := p.entries[id]
	closeNow := false
	if entry != nil {
		delete(p.entries, id)
		entry.retired = true
		closeNow = entry.borrowers == 0
	}
	p.mu.Unlock()
	if closeNow {
		entry.client.Close()
	}
}
func (p *ClientPool) Len() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.entries) }

// borrowRecent is the source sweep's Arc clone: it does not touch lastUsed or
// lastUse, so polling cannot keep an otherwise idle client alive indefinitely.
func (p *ClientPool) borrowRecent(id string) *ClientLease {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry := p.entries[id]
	if p.closed || entry == nil || p.clock().Sub(entry.lastUsed) >= clientIdleTTL {
		return nil
	}
	entry.borrowers++
	return &ClientLease{pool: p, entry: entry}
}
func (p *ClientPool) UsedAgo(id string) *time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if stamp, ok := p.lastUse[id]; ok {
		ago := p.clock().Sub(stamp)
		return &ago
	}
	return nil
}
func (p *ClientPool) Close() {
	p.mu.Lock()
	p.closed = true
	retired := []*Client{}
	for id, entry := range p.entries {
		delete(p.entries, id)
		entry.retired = true
		if entry.borrowers == 0 {
			retired = append(retired, entry.client)
		}
	}
	p.mu.Unlock()
	for _, client := range retired {
		client.Close()
	}
}
