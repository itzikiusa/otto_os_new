package browser

import (
	"container/heap"
	"sync"
	"time"
)

const LoginWindow = time.Minute
const LoginMaxAttempts = 3
const LoginMaxDomains = 10000

// LoginThrottle is shared per daemon host, counts accepted attempts regardless
// of result and never records rejected attempts. Clock injection is for private
// deterministic fixtures; production uses monotonic time.Now.
type LoginThrottle struct {
	mu       sync.Mutex
	domains  map[string][]time.Time
	now      func() time.Time
	expiries loginExpiries
}

// Each accepted attempt has one expiry entry. Rejected calls add no entries;
// at most LoginMaxDomains*LoginMaxAttempts timestamps are retained. Expiration
// stays lazy, exactly as the source throttle, without an idle background timer.
type loginExpiry struct {
	domain string
	at     time.Time
}
type loginExpiries []loginExpiry

func (h loginExpiries) Len() int           { return len(h) }
func (h loginExpiries) Less(i, j int) bool { return h[i].at.Before(h[j].at) }
func (h loginExpiries) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *loginExpiries) Push(v any)        { *h = append(*h, v.(loginExpiry)) }
func (h *loginExpiries) Pop() any {
	old := *h
	at := len(old) - 1
	v := old[at]
	old[at] = loginExpiry{}
	*h = old[:at]
	return v
}

func NewLoginThrottle(now func() time.Time) *LoginThrottle {
	if now == nil {
		now = time.Now
	}
	return &LoginThrottle{domains: map[string][]time.Time{}, now: now}
}
func (t *LoginThrottle) TryAcquire(domain string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	// Source pruning removes every expired attempt before the domain-cap check.
	// The heap finds precisely those domains; each still gets the same window
	// filter, including when a controlled clock moves backwards.
	for len(t.expiries) > 0 && now.Sub(t.expiries[0].at) >= LoginWindow {
		expired := heap.Pop(&t.expiries).(loginExpiry)
		times, exists := t.domains[expired.domain]
		if !exists {
			continue
		}
		kept := times[:0]
		for _, at := range times {
			if now.Sub(at) < LoginWindow {
				kept = append(kept, at)
			}
		}
		if len(kept) == 0 {
			delete(t.domains, expired.domain)
		} else {
			t.domains[expired.domain] = kept
		}
	}
	times, exists := t.domains[domain]
	if !exists && len(t.domains) >= LoginMaxDomains {
		return false
	}
	if len(times) >= LoginMaxAttempts {
		return false
	}
	t.domains[domain] = append(times, now)
	heap.Push(&t.expiries, loginExpiry{domain: domain, at: now})
	return true
}
