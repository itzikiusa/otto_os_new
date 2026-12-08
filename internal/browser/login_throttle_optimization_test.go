package browser

import (
	"math/rand"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Frozen original algorithm is an independent semantic oracle for the indexed
// implementation. It runs only a small mixed trace; source10k cap stays intact.
type originalLoginThrottle struct{ domains map[string][]time.Time }

func (o *originalLoginThrottle) acquire(domain string, now time.Time) bool {
	for key, times := range o.domains {
		kept := times[:0]
		for _, at := range times {
			if now.Sub(at) < LoginWindow {
				kept = append(kept, at)
			}
		}
		if len(kept) == 0 {
			delete(o.domains, key)
		} else {
			o.domains[key] = kept
		}
	}
	times, exists := o.domains[domain]
	if !exists && len(o.domains) >= LoginMaxDomains {
		return false
	}
	if len(times) >= LoginMaxAttempts {
		return false
	}
	o.domains[domain] = append(times, now)
	return true
}
func TestLoginThrottleOptimizationPreservesSourceTrace(t *testing.T) {
	now := time.Unix(1000, 0)
	actual := NewLoginThrottle(func() time.Time { return now })
	original := originalLoginThrottle{domains: map[string][]time.Time{}}
	r := rand.New(rand.NewSource(7483))
	steps := []time.Duration{0, time.Nanosecond, 59 * time.Second, 60 * time.Second, 61 * time.Second, -90 * time.Second, 10 * time.Second}
	for i := 0; i < 4096; i++ {
		now = now.Add(steps[r.Intn(len(steps))])
		domain := strconv.Itoa(r.Intn(32))
		if i%17 == 0 {
			domain = ""
		}
		got, want := actual.TryAcquire(domain), original.acquire(domain, now)
		if got != want || !reflect.DeepEqual(actual.domains, original.domains) {
			t.Fatalf("step%d domain%q decision%v/%v state differs", i, domain, got, want)
		}
	}
}
func TestLoginThrottleFullSourceDomainCapExpiresAtExactBoundary(t *testing.T) {
	now := time.Unix(1000, 0)
	th := NewLoginThrottle(func() time.Time { return now })
	for i := 0; i < LoginMaxDomains; i++ {
		if !th.TryAcquire(strconv.Itoa(i)) {
			t.Fatal("source capacity rejected early", i)
		}
	}
	now = now.Add(LoginWindow - time.Nanosecond)
	if th.TryAcquire("not tracked") {
		t.Fatal("live domain cap failed open")
	}
	now = now.Add(time.Nanosecond)
	if !th.TryAcquire("not tracked") {
		t.Fatal("exact boundary did not release expired domain slots")
	}
	if len(th.domains) != 1 || len(th.domains["not tracked"]) != 1 || !th.domains["not tracked"][0].Equal(now) {
		t.Fatal("expiry/rejection accounting", len(th.domains), th.domains["not tracked"])
	}
}
func TestLoginThrottleSourceBudgetRemainsAtomic(t *testing.T) {
	now := time.Unix(1000, 0)
	th := NewLoginThrottle(func() time.Time { return now })
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if th.TryAcquire("same") {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != LoginMaxAttempts || len(th.domains) != 1 || len(th.domains["same"]) != LoginMaxAttempts {
		t.Fatal("parallel attempts changed source budget", allowed.Load(), th.domains)
	}
}
