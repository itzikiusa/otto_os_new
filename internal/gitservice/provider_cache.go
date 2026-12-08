package gitservice

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"otto/internal/core"
	"otto/internal/serdejson"
	"strings"
	"sync"
	"time"
)

type providerPage struct {
	etag      *string
	body, url string
	next      *string
	fetched   time.Time
}
type providerPageFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	body    string
	next    *string
	err     error
}
type ProviderPageCache struct {
	lookup                               *providerLookupCache
	mu                                   sync.Mutex
	entries                              map[string]providerPage
	flights                              map[string]*providerPageFlight
	generations                          map[string]uint64
	floor, next                          uint64
	bytes, maxBytes, maxBody, maxEntries int
}

func NewProviderPageCache() *ProviderPageCache {
	return &ProviderPageCache{lookup: newProviderLookupCache(), entries: map[string]providerPage{}, flights: map[string]*providerPageFlight{}, generations: map[string]uint64{}, maxBytes: 32 << 20, maxBody: 2 << 20, maxEntries: 512}
}

var defaultProviderPages = NewProviderPageCache()

func ProviderRepoScope(raw string) *string {
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	origin, err := HTTPOrigin(raw)
	if err != nil {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	for i, part := range parts {
		if part != "repos" && part != "repositories" && part != "projects" {
			continue
		}
		take := 2
		if part == "projects" {
			take = 1
		}
		if len(parts) < i+1+take {
			return nil
		}
		scope := origin + "/" + strings.Join(parts[:i+take+1], "/") + "/"
		return &scope
	}
	return nil
}
func providerHostScope(raw string) *string {
	origin, err := HTTPOrigin(raw)
	if err != nil {
		return nil
	}
	return ptr(origin + "/")
}
func (m *ProviderPageCache) generationLocked(raw string) uint64 {
	generation := uint64(0)
	for _, scope := range []*string{ProviderRepoScope(raw), providerHostScope(raw)} {
		if scope != nil {
			value, ok := m.generations[*scope]
			if !ok {
				value = m.floor
			}
			if value > generation {
				generation = value
			}
		}
	}
	return generation
}
func (m *ProviderPageCache) WriteGeneration(raw string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generationLocked(raw)
}
func (m *ProviderPageCache) removeLocked(key string) {
	if old, ok := m.entries[key]; ok {
		m.bytes -= len(old.body)
		delete(m.entries, key)
	}
}
func (m *ProviderPageCache) Invalidate(raw string) {
	if strings.HasSuffix(strings.SplitN(raw, "?", 2)[0], "/graphql") {
		return
	}
	scope := ProviderRepoScope(raw)
	if scope == nil {
		scope = providerHostScope(raw)
	}
	if scope == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.next++
	if len(m.generations) >= 1024 {
		if _, ok := m.generations[*scope]; !ok {
			m.generations = map[string]uint64{}
			m.floor = m.next
		}
	}
	m.generations[*scope] = m.next
	bare := strings.TrimRight(*scope, "/")
	for key, slot := range m.entries {
		if strings.HasPrefix(slot.url, *scope) || slot.url == bare {
			m.removeLocked(key)
		}
	}
}
func (m *ProviderPageCache) storeLocked(key string, slot providerPage, generation uint64) {
	if m.generationLocked(slot.url) != generation {
		return
	}
	m.removeLocked(key)
	if len(slot.body) > m.maxBody || len(slot.body) > m.maxBytes {
		return
	}
	for len(m.entries) > 0 && (len(m.entries) >= m.maxEntries || m.bytes+len(slot.body) > m.maxBytes) {
		oldest := ""
		var at time.Time
		for key, entry := range m.entries {
			if oldest == "" || entry.fetched.Before(at) {
				oldest, at = key, entry.fetched
			}
		}
		m.removeLocked(oldest)
	}
	m.entries[key] = slot
	m.bytes += len(slot.body)
}
func providerPageKey(raw string, headers http.Header) string {
	auth := headers.Get("Authorization")
	if headers.Values("Authorization") == nil {
		auth = headers.Get("PRIVATE-TOKEN")
	}
	sum := sha256.Sum256([]byte(raw + "\x00" + auth))
	return hex.EncodeToString(sum[:])
}
func (p *ProviderHTTP) GetCachedPage(req *http.Request) (string, *string, error) {
	raw := req.URL.String()
	key := providerPageKey(raw, req.Header)
	m := p.cache
	m.mu.Lock()
	cached, hasCached := m.entries[key]
	if hasCached && time.Since(cached.fetched) > time.Hour {
		m.removeLocked(key)
		hasCached = false
	}
	if hasCached && time.Since(cached.fetched) < 15*time.Second {
		m.mu.Unlock()
		return cached.body, cached.next, nil
	}
	generation := m.generationLocked(raw)
	flightKey := fmt.Sprintf("%s@%d", key, generation)
	flight := m.flights[flightKey]
	if flight == nil {
		shared, cancel := context.WithCancel(context.Background())
		flight = &providerPageFlight{done: make(chan struct{}), cancel: cancel}
		m.flights[flightKey] = flight
		go func(flight *providerPageFlight) {
			body, next, err := p.fetchProviderPage(shared, req, raw, key, cached, hasCached, generation)
			m.mu.Lock()
			flight.body, flight.next, flight.err = body, next, err
			if m.flights[flightKey] == flight {
				delete(m.flights, flightKey)
			}
			close(flight.done)
			m.mu.Unlock()
			cancel()
		}(flight)
	}
	flight.waiters++
	m.mu.Unlock()
	select {
	case <-req.Context().Done():
		m.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			flight.cancel()
			if m.flights[flightKey] == flight {
				delete(m.flights, flightKey)
			}
		}
		m.mu.Unlock()
		return "", nil, req.Context().Err()
	case <-flight.done:
		m.mu.Lock()
		flight.waiters--
		body, next, err := flight.body, flight.next, flight.err
		m.mu.Unlock()
		return body, next, err
	}
}
func (p *ProviderHTTP) fetchProviderPage(ctx context.Context, original *http.Request, raw, key string, cached providerPage, hasCached bool, generation uint64) (string, *string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", nil, p.transportError(err)
	}
	req.Header = original.Header.Clone()
	if hasCached && cached.etag != nil {
		req.Header.Set("If-None-Match", *cached.etag)
	}
	resp, err := p.send(req, true)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	m := p.cache
	if resp.StatusCode == 304 && hasCached && cached.etag != nil {
		m.mu.Lock()
		var next *string
		if m.generationLocked(raw) == generation {
			if current, ok := m.entries[key]; ok {
				current.fetched = time.Now()
				m.entries[key] = current
				next = current.next
			}
		}
		m.mu.Unlock()
		return cached.body, next, nil
	}
	const maxProviderPageBodyBytes = 16 << 20
	if resp.ContentLength > maxProviderPageBodyBytes {
		return "", nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("%s: response body (%d bytes) exceeded %d byte cap", p.provider, resp.ContentLength, maxProviderPageBodyBytes)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderPageBodyBytes+1))
	if err != nil {
		return "", nil, core.Error{Kind: core.Upstream, Detail: p.provider + ": body read: " + err.Error()}
	}
	if len(body) > maxProviderPageBodyBytes {
		return "", nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("%s: response body exceeded %d byte cap", p.provider, maxProviderPageBodyBytes)}
	}
	text := lossyUTF8(body)
	next := ProviderNextLink(resp.Header)
	if next == nil {
		next = providerNextPageURL(raw, resp.Header)
	}
	var etag *string
	if values := resp.Header.Values("ETag"); len(values) > 0 {
		value := values[0]
		etag = &value
	}
	m.mu.Lock()
	if ctx.Err() == nil {
		m.storeLocked(key, providerPage{etag, text, raw, next, time.Now()}, generation)
	}
	m.mu.Unlock()
	return text, next, nil
}
func (p *ProviderHTTP) GetCached(req *http.Request) (string, error) {
	body, _, err := p.GetCachedPage(req)
	return body, err
}
func (p *ProviderHTTP) GetCachedJSON(req *http.Request) (json.RawMessage, error) {
	body, err := p.GetCached(req)
	if err != nil {
		return nil, err
	}
	if _, parseErr := serdejson.ParseValue([]byte(body)); parseErr != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: p.provider + ": bad json: invalid JSON response"}
	}
	return json.RawMessage(body), nil
}

// JSONPages preserves object pages (checks/status APIs); PaginateJSON flattens
// only array pages. Every page is origin-checked before credentials are sent.
func (p *ProviderHTTP) JSONPages(first *http.Request, authHeader, authValue string, cached bool) ([]json.RawMessage, error) {
	pages := []json.RawMessage{}
	current := first
	for len(pages) < 20 {
		var body string
		var next *string
		var err error
		if cached {
			body, next, err = p.GetCachedPage(current)
		} else {
			var resp *http.Response
			resp, err = p.Send(current)
			if err == nil {
				next = ProviderNextLink(resp.Header)
				data, e := io.ReadAll(resp.Body)
				resp.Body.Close()
				body = lossyUTF8(data)
				if e != nil {
					err = p.transportError(e)
				}
			}
		}
		if err != nil {
			return nil, err
		}
		if _, parseErr := serdejson.ParseValue([]byte(body)); parseErr != nil {
			return nil, core.Error{Kind: core.Upstream, Detail: p.provider + ": bad json: invalid JSON response"}
		}
		pages = append(pages, json.RawMessage(body))
		if next == nil || len(pages) >= 20 || !ProviderSameOrigin(first.URL, *next) {
			break
		}
		current, err = http.NewRequestWithContext(first.Context(), http.MethodGet, *next, nil)
		if err != nil {
			return nil, p.transportError(err)
		}
		current.Header.Set(authHeader, authValue)
	}
	return pages, nil
}
func (p *ProviderHTTP) PaginateJSON(first *http.Request, authHeader, authValue string, cached bool) ([]json.RawMessage, error) {
	var pages []json.RawMessage
	var err error
	if cached {
		pages, err = p.JSONPages(first, authHeader, authValue, true)
		if err != nil {
			return nil, err
		}
	} else {
		pages = []json.RawMessage{}
		current := first
		for len(pages) < 20 {
			resp, err := p.Send(current)
			if err != nil {
				return nil, err
			}
			next := ProviderNextLink(resp.Header)
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				return nil, p.transportError(readErr)
			}
			if _, err = serdejson.ParseValue(body); err != nil {
				return nil, core.Error{Kind: core.Upstream, Detail: p.provider + ": bad json: " + err.Error()}
			}
			pages = append(pages, json.RawMessage(body))
			if next == nil || len(pages) >= 20 || !ProviderSameOrigin(first.URL, *next) {
				break
			}
			current, err = http.NewRequestWithContext(first.Context(), http.MethodGet, *next, nil)
			if err != nil {
				return nil, p.transportError(err)
			}
			current.Header.Set(authHeader, authValue)
		}
	}
	all := []json.RawMessage{}
	for _, page := range pages {
		var rows []json.RawMessage
		if json.Unmarshal(page, &rows) == nil {
			all = append(all, rows...)
		}
	}
	return all, nil
}

func (m *ProviderPageCache) MemoRead(raw, auth string) (string, bool) {
	headers := http.Header{}
	headers.Set("Authorization", auth)
	key := providerPageKey(raw, headers)
	m.mu.Lock()
	defer m.mu.Unlock()
	slot, ok := m.entries[key]
	if !ok {
		return "", false
	}
	if time.Since(slot.fetched) > time.Hour {
		m.removeLocked(key)
		return "", false
	}
	if time.Since(slot.fetched) >= 15*time.Second {
		return "", false
	}
	return slot.body, true
}
func (m *ProviderPageCache) MemoStore(raw, auth, body string, generation uint64) {
	headers := http.Header{}
	headers.Set("Authorization", auth)
	key := providerPageKey(raw, headers)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.storeLocked(key, providerPage{body: body, url: raw, fetched: time.Now()}, generation)
}
