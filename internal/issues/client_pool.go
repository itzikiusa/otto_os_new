package issues

import (
	"crypto/sha256"
	"net/http"
	"strings"
	"sync"
)

// ClientPool scopes the source bounded HTTP transport cache to an owner. Source
// constructors use the process pool; a daemon can own a separate pool and drain
// its handlers before closing idle connections without disturbing other owners.
// The zero value is usable. Closing idle connections does not cancel requests or
// permanently disable clients; request admission/cancellation belongs to the host.
type ClientPool struct {
	sync.Mutex
	clock   uint64
	entries map[[32]byte]issueCachedClient
}

func NewClientPool() *ClientPool { return &ClientPool{entries: make(map[[32]byte]issueCachedClient)} }

var issueClients = NewClientPool()

func cachedIssueClient(key string) *http.Client { return issueClients.cached(key) }
func (p *ClientPool) cached(key string) *http.Client {
	if p == nil {
		p = issueClients
	}
	k := sha256.Sum256([]byte(key))
	p.Lock()
	defer p.Unlock()
	if p.entries == nil {
		p.entries = make(map[[32]byte]issueCachedClient)
	}
	p.clock++
	if c, ok := p.entries[k]; ok {
		c.used = p.clock
		p.entries[k] = c
		return c.client
	}
	for len(p.entries) >= 32 {
		var oldest [32]byte
		used := ^uint64(0)
		for key, c := range p.entries {
			if c.used < used {
				oldest, used = key, c.used
			}
		}
		p.entries[oldest].client.CloseIdleConnections()
		delete(p.entries, oldest)
	}
	c := buildIssueClient(false)
	p.entries[k] = issueCachedClient{c, p.clock}
	return c
}

// CloseIdleConnections snapshots this pool only. Call after owner handlers have
// been cancelled/joined for deterministic shutdown; concurrent lookups and active
// requests remain safe, and unrelated scoped/process pools are never touched.
func (p *ClientPool) CloseIdleConnections() {
	if p == nil {
		return
	}
	p.Lock()
	clients := make([]*http.Client, 0, len(p.entries))
	for _, c := range p.entries {
		clients = append(clients, c.client)
	}
	p.Unlock()
	for _, c := range clients {
		c.CloseIdleConnections()
	}
}
func (p *ClientPool) TrackerForAccount(account IssueAccount, token string) *Tracker {
	if account.Provider == Linear {
		return &Tracker{linear: &LinearClient{LinearGraphQL, linearAuthValue(token), p.cached("linear\x00https://api.linear.app")}}
	}
	return &Tracker{jira: &JiraClient{newAtlassianTransportWithClients("jira", strings.TrimRight(account.BaseURL, "/"), account.Email, token, p)}}
}
func (p *ClientPool) ConfluenceForAccount(account IssueAccount, token string) (*ConfluenceClient, error) {
	if e := RequireConfluence(account); e != nil {
		return nil, e
	}
	return newConfluenceClientWithClients(account.BaseURL, account.Email, token, p), nil
}
