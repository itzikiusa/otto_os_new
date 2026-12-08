package authhttp

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Source login_throttle.rs and share_throttle.rs use process-local sliding
// failure windows, not a generic token bucket. A successful extend is not proof
// of knowledge and therefore never clears the share-IP tally.
type attempts struct {
	failures []time.Time
	locked   time.Time
}
type tally struct {
	mu   sync.Mutex
	keys map[string]*attempts
	now  func() time.Time
}

func newTally(now func() time.Time) *tally { return &tally{keys: map[string]*attempts{}, now: now} }

const failureWindow = 15 * time.Minute
const maxTrackedKeys = 10000

func (t *tally) prune(now time.Time) {
	for k, v := range t.keys {
		live := v.failures[:0]
		for _, at := range v.failures {
			if now.Sub(at) < failureWindow {
				live = append(live, at)
			}
		}
		v.failures = live
		if len(live) == 0 && !v.locked.After(now) {
			delete(t.keys, k)
		}
	}
}
func (t *tally) locked(keys ...string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	var wait time.Duration
	for _, k := range keys {
		if v := t.keys[k]; v != nil {
			if v.locked.After(now) {
				if d := v.locked.Sub(now); d > wait {
					wait = d
				}
			} else if !v.locked.IsZero() {
				v.locked = time.Time{}
				v.failures = nil
			}
		}
	}
	return wait
}
func (t *tally) full(keys ...string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.keys) < maxTrackedKeys {
		return false
	}
	t.prune(t.now())
	if len(t.keys) < maxTrackedKeys {
		return false
	}
	for _, k := range keys {
		if _, ok := t.keys[k]; !ok {
			return true
		}
	}
	return false
}
func (t *tally) fail(key string, threshold int, pinned bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	v := t.keys[key]
	if v == nil {
		if len(t.keys) >= maxTrackedKeys {
			t.prune(now)
		}
		if len(t.keys) >= maxTrackedKeys && !pinned {
			return
		}
		v = &attempts{}
		t.keys[key] = v
	}
	live := v.failures[:0]
	for _, at := range v.failures {
		if now.Sub(at) < failureWindow {
			live = append(live, at)
		}
	}
	v.failures = append(live, now)
	if len(v.failures) >= threshold {
		v.locked = now.Add(failureWindow)
	}
}
func (t *tally) clear(keys ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, key := range keys {
		delete(t.keys, key)
	}
}
func clientKey(ip netip.Addr) string {
	ip = ip.Unmap()
	if ip.Is6() && !ip.IsLoopback() {
		return "ip:" + netip.PrefixFrom(ip, 64).Masked().String()
	}
	return "ip:" + ip.String()
}
func pairKey(ip netip.Addr, user string) string {
	if !ip.IsValid() {
		return userKey(user)
	}
	return strings.TrimPrefix(clientKey(ip), "ip:") + "|" + strings.ToLower(strings.TrimSpace(user))
}
func userKey(user string) string { return "user:" + strings.ToLower(strings.TrimSpace(user)) }

type extendBudget struct {
	mu   sync.Mutex
	keys map[string][]time.Time
	now  func() time.Time
}

func (b *extendBudget) take(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	for k, v := range b.keys {
		live := v[:0]
		for _, at := range v {
			if now.Sub(at) < time.Hour {
				live = append(live, at)
			}
		}
		if len(live) == 0 {
			delete(b.keys, k)
		} else {
			b.keys[k] = live
		}
	}
	if len(b.keys) >= maxTrackedKeys && b.keys[id] == nil {
		var oldest string
		var at time.Time
		for k, v := range b.keys {
			if oldest == "" || v[len(v)-1].Before(at) {
				oldest = k
				at = v[len(v)-1]
			}
		}
		delete(b.keys, oldest)
	}
	if len(b.keys[id]) >= 3 {
		return false
	}
	b.keys[id] = append(b.keys[id], now)
	return true
}
func (b *extendBudget) refund(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v := b.keys[id]
	if len(v) > 0 {
		b.keys[id] = v[:len(v)-1]
	}
}

// Limits matches the source process-global login/share/extend stores. Supply a
// fresh instance only for isolated test state or an explicitly independent
// service boundary; constructing another HTTP router never resets production
// budgets. Clock injection avoids sleeps in sliding-window regression tests.
type Limits struct {
	login  *tally
	share  *tally
	budget *extendBudget
}

func NewLimits(now func() time.Time) *Limits {
	if now == nil {
		now = time.Now
	}
	return &Limits{login: newTally(now), share: newTally(now), budget: &extendBudget{keys: map[string][]time.Time{}, now: now}}
}

var processLimits = NewLimits(time.Now)

// ProcessLimits is the source process-global budget shared by HTTP share
// redemption and terminal WebSocket failed authentication. Independent routers
// must reuse it; tests may explicitly inject a fresh NewLimits instance.
func ProcessLimits() *Limits { return processLimits }

// CheckShareIP exposes the same per-IP / IPv6-/64 tally used by verify/extend.
// It checks only: terminal callers authenticate FIRST, and valid credentials
// never consult or clear a failed-attempt lockout. A full untrackable map fails
// closed with the source 60-second retry hint.
func (l *Limits) CheckShareIP(ip netip.Addr) time.Duration {
	key := clientKey(ip)
	wait := l.share.locked(key)
	if wait == 0 && l.share.full(key) {
		return time.Minute
	}
	return wait
}
func (l *Limits) RecordShareFailure(ip netip.Addr) { l.share.fail(clientKey(ip), 10, false) }
