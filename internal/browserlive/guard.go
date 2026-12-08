package browserlive

import (
	"context"
	"encoding/json"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"sync"
	"time"
)

const VerdictTTL = 60 * time.Second
const VerdictCapacity = 1024

type Paused struct {
	RequestID    string
	URL          string
	Method       string
	ResourceType *string
	FrameID      *string
}

func valueField(v any, k string) any {
	switch v := v.(type) {
	case map[string]any:
		return v[k]
	case orderedjson.Object:
		x, _ := v.Get(k)
		return x
	case *orderedjson.Object:
		x, _ := v.Get(k)
		return x
	}
	return nil
}
func ParsePaused(v any) (Paused, bool) {
	if raw, ok := v.(json.RawMessage); ok {
		var e error
		v, e = orderedjson.Decode(raw)
		if e != nil {
			return Paused{}, false
		}
	}
	id, ok := valueField(v, "requestId").(string)
	if !ok {
		return Paused{}, false
	}
	request := valueField(v, "request")
	u, _ := valueField(request, "url").(string)
	method, ok := valueField(request, "method").(string)
	if !ok {
		method = "GET"
	}
	b := []byte(method)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
	}
	p := Paused{RequestID: id, URL: u, Method: string(b)}
	if s, ok := valueField(v, "resourceType").(string); ok {
		p.ResourceType = &s
	}
	if s, ok := valueField(v, "frameId").(string); ok {
		p.FrameID = &s
	}
	return p, true
}
func (p Paused) IsDocument() bool { return p.ResourceType == nil || *p.ResourceType == "Document" }
func IsOutwardMethod(method string) bool {
	return method != "GET" && method != "HEAD" && method != "OPTIONS"
}

type DecisionKind uint8

const (
	Continue DecisionKind = iota
	Fail
	HoldOutward
)

type Decision struct {
	Kind     DecisionKind
	Document bool
}

func Decide(allowed bool, p Paused, mainFrame, agentDrives bool) Decision {
	if !allowed {
		return Decision{Kind: Fail, Document: p.IsDocument()}
	}
	if agentDrives && mainFrame && p.IsDocument() && IsOutwardMethod(p.Method) {
		return Decision{Kind: HoldOutward}
	}
	return Decision{Kind: Continue}
}
func OriginKey(raw string) string {
	u, e := whatwg.Parse(raw)
	if e != nil {
		return raw
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme() {
		case "http", "ws":
			port = "80"
		case "https", "wss":
			port = "443"
		case "ftp":
			port = "21"
		default:
			port = "0"
		}
	}
	return u.Scheme() + "://" + u.Hostname() + ":" + port
}
func DisplayOrigin(raw string) string {
	u, e := whatwg.Parse(raw)
	if e != nil {
		return ""
	}
	switch u.Scheme() {
	case "http", "https", "ws", "wss", "ftp":
		return u.Scheme() + "://" + u.Host()
	case "blob":
		origin := DisplayOrigin(u.Pathname())
		if origin == "" {
			return "null"
		}
		return origin
	default:
		return "null"
	}
}
func HostOf(raw string) string {
	u, e := whatwg.Parse(raw)
	if e != nil {
		return ""
	}
	return u.Hostname()
}

type verdictEntry struct {
	Allowed bool
	At      time.Time
}
type VerdictCache struct {
	mu      sync.Mutex
	entries map[string]verdictEntry
	check   func(context.Context, string) bool
}

func NewVerdictCache(check func(context.Context, string) bool) *VerdictCache {
	return &VerdictCache{check: check}
}
func (c *VerdictCache) Get(key string, now time.Time) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	return v.Allowed, ok && now.Sub(v.At) < VerdictTTL
}
func (c *VerdictCache) Insert(key string, allowed bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= VerdictCapacity {
		c.entries = nil
	}
	if c.entries == nil {
		c.entries = make(map[string]verdictEntry)
	}
	c.entries[key] = verdictEntry{allowed, now}
}
func (c *VerdictCache) Vet(ctx context.Context, raw string) bool {
	now := time.Now()
	key := OriginKey(raw)
	if v, ok := c.Get(key, now); ok {
		return v
	}
	var allowed bool
	if c.check != nil {
		allowed = c.check(ctx, raw)
	} else {
		u, e := whatwg.Parse(raw)
		if e == nil {
			switch u.Scheme() {
			case "data", "blob", "about":
				allowed = true
			default:
				allowed = netguard.CheckURL(ctx, raw) == nil
			}
		}
	}
	c.Insert(key, allowed, now)
	return allowed
}
