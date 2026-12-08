package browserhttp

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"otto/internal/browser"
	"strings"
	"sync"
	"time"
)

func VaultNotePath(url string) string {
	for _, prefix := range []string{"https://", "http://"} {
		for strings.HasPrefix(url, prefix) {
			url = strings.TrimPrefix(url, prefix)
		}
	}
	var b strings.Builder
	dash := false
	for _, c := range url {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			if c >= 'A' && c <= 'Z' {
				c += 32
			}
			b.WriteRune(c)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 80 {
		slug = slug[:80]
	}
	if slug == "" {
		slug = "page"
	}
	return "browser/" + slug + ".md"
}
func yamlScalar(v string) string {
	r := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\r", "\\r", "\n", "\\n")
	return "\"" + r.Replace(v) + "\""
}
func BuildVaultNote(url, title, summary string, marks []browser.Annotation, now time.Time) string {
	out := fmt.Sprintf("---\nurl: %s\ntitle: %s\nsaved: %s\ntags: [browser]\n---\n\n# %s\n\n## Summary\n\n%s\n", yamlScalar(url), yamlScalar(title), now.UTC().Format("2006-01-02"), browser.NeutralizeForgedPrefixes(title), browser.NeutralizeForgedPrefixes(summary))
	for i, a := range marks {
		out += fmt.Sprintf("\n## Mark %d\n\n- Selector: `%s`\n- Excerpt: %s\n- Note: %s\n", i+1, browser.NeutralizeForgedPrefixes(a.Selector), browser.NeutralizeForgedPrefixes(a.Excerpt), browser.NeutralizeForgedPrefixes(a.Comment))
	}
	return out
}

// The governed login path shares the existing source throttle implementation.
// Its clock/cap/window semantics and accepted-attempt accounting stay identical.
type LoginThrottle = browser.LoginThrottle

func NewLoginThrottle(now func() time.Time) *LoginThrottle {
	return browser.NewLoginThrottle(now)
}

var processBrowserLoginThrottle = NewLoginThrottle(nil)

type proxyTicket struct {
	url     string
	expires time.Time
}
type ProxyTickets struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]proxyTicket
}

func NewProxyTickets(now func() time.Time) *ProxyTickets {
	if now == nil {
		now = time.Now
	}
	return &ProxyTickets{now: now, entries: make(map[string]proxyTicket)}
}
func (s *ProxyTickets) Mint(url string, ttl time.Duration) (string, error) {
	var token [32]byte
	if _, e := rand.Read(token[:]); e != nil {
		return "", e
	}
	ticket := hex.EncodeToString(token[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for key, t := range s.entries {
		if !t.expires.After(now) {
			delete(s.entries, key)
		}
	}
	if len(s.entries) >= 1024 {
		oldest := ""
		var expiry time.Time
		for key, t := range s.entries {
			if oldest == "" || t.expires.Before(expiry) {
				oldest = key
				expiry = t.expires
			}
		}
		delete(s.entries, oldest)
	}
	s.entries[ticket] = proxyTicket{url, now.Add(ttl)}
	return ticket, nil
}
func (s *ProxyTickets) Redeem(ticket, url string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, exists := s.entries[ticket]
	delete(s.entries, ticket)
	return exists && t.expires.After(s.now()) && t.url == url
}
