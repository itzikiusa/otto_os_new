package browser

import (
	"context"
	whatwgurl "github.com/nlnwa/whatwg-url/url"
	"strings"
	"sync"
	"time"
)

type cachedPage struct {
	page  Page
	at    time.Time
	bytes int
}
type pageGate struct {
	token chan struct{}
	refs  int
}

// PageCache is independent of engine lifetime. Pages contain only immutable
// strings and callers receive values, so no caller can mutate cached state.
type PageCache struct {
	mu      sync.Mutex
	entries map[string]cachedPage
	bytes   int
	gates   map[string]*pageGate
	now     func() time.Time
	ttl     time.Duration
}

func NewPageCache() *PageCache {
	return &PageCache{entries: map[string]cachedPage{}, gates: map[string]*pageGate{}, now: time.Now, ttl: time.Minute}
}
func cacheKey(scope, raw string) string {
	normalized := raw
	if u, err := whatwgurl.Parse(raw); err == nil {
		normalized = u.Href(true)
	}
	return scope + "\n" + normalized
}
func hostOf(raw string) string {
	if u, err := whatwgurl.Parse(raw); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return raw
}
func (c *PageCache) get(key string, newerThan time.Time) (Page, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return Page{}, false
	}
	if c.now().Sub(e.at) >= c.ttl {
		delete(c.entries, key)
		c.bytes -= e.bytes
		return Page{}, false
	}
	if !newerThan.IsZero() && e.at.Before(newerThan) {
		return Page{}, false
	}
	return e.page, true
}
func (c *PageCache) put(key string, p Page) {
	bytes := len(p.HTML) + len(p.Markdown)
	if bytes > PageCacheMaxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if old, ok := c.entries[key]; ok {
		delete(c.entries, key)
		c.bytes -= old.bytes
	}
	for k, e := range c.entries {
		if now.Sub(e.at) >= c.ttl {
			delete(c.entries, k)
			c.bytes -= e.bytes
		}
	}
	for len(c.entries) >= PageCacheMaxEntries || c.bytes+bytes > PageCacheMaxBytes {
		var oldest string
		var at time.Time
		for k, e := range c.entries {
			if at.IsZero() || e.at.Before(at) {
				oldest = k
				at = e.at
			}
		}
		if at.IsZero() {
			break
		}
		c.bytes -= c.entries[oldest].bytes
		delete(c.entries, oldest)
	}
	c.entries[key] = cachedPage{p, now, bytes}
	c.bytes += bytes
}
func (c *PageCache) gate(ctx context.Context, key string) (func(), error) {
	c.mu.Lock()
	g := c.gates[key]
	if g == nil {
		g = &pageGate{token: make(chan struct{}, 1)}
		g.token <- struct{}{}
		c.gates[key] = g
	}
	g.refs++
	c.mu.Unlock()
	drop := func() {
		c.mu.Lock()
		g.refs--
		if g.refs == 0 && c.gates[key] == g {
			delete(c.gates, key)
		}
		c.mu.Unlock()
	}
	select {
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	case <-g.token:
	}
	if err := ctx.Err(); err != nil {
		g.token <- struct{}{}
		drop()
		return nil, err
	}
	return func() { g.token <- struct{}{}; drop() }, nil
}
func (c *PageCache) InvalidateHost(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		_, requested, _ := strings.Cut(k, "\n")
		if hostOf(requested) == host || hostOf(e.page.URL) == host {
			delete(c.entries, k)
			c.bytes -= e.bytes
		}
	}
}
