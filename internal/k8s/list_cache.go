package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/rusthash"
	"strings"
	"sync"
	"time"
)

const ListTTL = 10 * time.Second
const ListCapacity = 256
const ListTouchEvery = 60 * time.Second

type Listed struct {
	Version string
	Body    string
}

func ListVersion(kind string, items []Row, hasMetrics bool) string {
	h := rusthash.New()
	h.Str(kind)
	h.Bool(hasMetrics)
	h.Usize(uint64(len(items)))
	for _, r := range items {
		if r.UID == "" {
			h.Str(r.Namespace)
			h.Str(r.Name)
		} else {
			h.Str(r.UID)
		}
		h.Str(r.ResourceVersion)
		if r.ResourceVersion == "" {
			h.Str(r.Status)
			h.OptionString(r.Ready)
			h.OptionI64(r.Restarts)
			h.StringMap(r.Extra)
			h.OptionI64(r.CreatedAt)
		}
		var cpu, mem *int64
		if r.CPU != nil {
			v := (*r.CPU + 5) / 10
			cpu = &v
		}
		if r.Mem != nil {
			v := (*r.Mem + (1 << 19)) >> 20
			mem = &v
		}
		h.OptionI64(cpu)
		h.OptionI64(mem)
	}
	return fmt.Sprintf("%016x", h.Finish())
}
func BuildListed(kind string, items []Row, hasMetrics bool) *Listed {
	version := ListVersion(kind, items, hasMetrics)
	wireItems := make([]Row, len(items))
	copy(wireItems, items)
	for i := range wireItems {
		if wireItems[i].Labels == nil {
			wireItems[i].Labels = map[string]string{}
		}
		if wireItems[i].Extra == nil {
			wireItems[i].Extra = map[string]string{}
		}
	}
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	payload := struct {
		Kind       string `json:"kind"`
		Version    string `json:"version"`
		HasMetrics bool   `json:"has_metrics"`
		Items      []Row  `json:"items"`
	}{kind, version, hasMetrics, wireItems}
	_ = encoder.Encode(payload)
	return &Listed{Version: version, Body: strings.TrimSuffix(body.String(), "\n")}
}
func ListCacheKey(cluster, kind string, ns, label, q *string, metrics bool) string {
	trim := func(p *string) string {
		if p == nil {
			return ""
		}
		return strings.TrimSpace(*p)
	}
	return fmt.Sprintf("res:%s\x1f%s\x1f%s\x1f%s\x1f%s\x1f%t", cluster, kind, trim(ns), trim(label), trim(q), metrics)
}
func ListETagMatches(header, version string) bool {
	for _, token := range strings.Split(header, ",") {
		token = strings.TrimSpace(token)
		if token == "*" || strings.Trim(strings.TrimPrefix(token, "W/"), `"`) == version {
			return true
		}
	}
	return false
}

type listedEntry struct {
	at    time.Time
	value *Listed
}

// ListCache is shared by the console service. Admission must happen before Get;
// the key includes metric visibility but does not replace resource access.
type ListCache struct {
	mu      sync.Mutex
	entries map[string]listedEntry
	touches map[string]time.Time
	now     func() time.Time
}

func NewListCache() *ListCache {
	return &ListCache{entries: map[string]listedEntry{}, touches: map[string]time.Time{}, now: time.Now}
}
func (c *ListCache) Get(key string) *Listed {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || c.now().Sub(e.at) >= ListTTL {
		return nil
	}
	return e.value
}
func (c *ListCache) Put(key string, value *Listed) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for key, e := range c.entries {
		if now.Sub(e.at) >= ListTTL {
			delete(c.entries, key)
		}
	}
	if len(c.entries) >= ListCapacity {
		clear(c.entries)
	}
	c.entries[key] = listedEntry{now, value}
}
func (c *ListCache) ForgetCluster(cluster string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefix := "res:" + cluster + "\x1f"
	for key := range c.entries {
		if strings.HasPrefix(key, prefix) {
			delete(c.entries, key)
		}
	}
}

func (c *ListCache) TouchThrottled(ctx context.Context, repo *ClustersRepo, id string) {
	c.mu.Lock()
	now := c.now()
	last, ok := c.touches[id]
	due := !ok || now.Sub(last) >= ListTouchEvery
	if due {
		c.touches[id] = now
	}
	c.mu.Unlock()
	if due {
		_ = repo.Touch(ctx, id)
	}
}
