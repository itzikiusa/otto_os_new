package authhttp

import (
	"fmt"
	"net/netip"
	"testing"
	"time"
)

func TestThrottleWindowExpiryPinnedCapacityAndCaseBuckets(t *testing.T) {
	now := time.Now()
	store := newTally(func() time.Time { return now })
	pair := pairKey(netip.MustParseAddr("2001:db8:1234:5::1"), " Root ")
	if pair != pairKey(netip.MustParseAddr("2001:db8:1234:5::99"), "ROOT") {
		t.Fatal("IPv6/case rotation creates fresh key")
	}
	if pairKey(netip.Addr{}, " Root ") != userKey("root") {
		t.Fatal("missing IP must collapse to username key")
	}
	if clientKey(netip.MustParseAddr("::1")) != "ip:::1" {
		t.Fatal("IPv6 desktop loopback must not bucket to ::/64")
	}
	if clientKey(netip.MustParseAddr("::ffff:192.0.2.3")) != clientKey(netip.MustParseAddr("192.0.2.3")) {
		t.Fatal("mapped IPv4 did not collapse")
	}
	for i := 0; i < 5; i++ {
		store.fail(pair, 5, true)
	}
	if store.locked(pair) <= 0 {
		t.Fatal("fifth failure not locked")
	}
	now = now.Add(failureWindow)
	if store.locked(pair) != 0 {
		t.Fatal("lock did not expire")
	}
	for i := 0; i < maxTrackedKeys; i++ {
		store.fail(fmt.Sprint(i), 5, false)
	}
	if !store.full("absent") {
		t.Fatal("full map failed open")
	}
	store.fail("pinned-root", 5, true)
	if store.keys["pinned-root"] == nil {
		t.Fatal("known-account key lost under saturation")
	}
	now = now.Add(failureWindow)
	if store.full("absent") {
		t.Fatal("stale failures never pruned")
	}
}
func TestExtendBudgetOnlyThreeAndFailedSendRefunds(t *testing.T) {
	now := time.Now()
	budget := &extendBudget{keys: map[string][]time.Time{}, now: func() time.Time { return now }}
	for i := 0; i < 3; i++ {
		if !budget.take("real-share") {
			t.Fatal("budget denied too soon")
		}
	}
	if budget.take("real-share") {
		t.Fatal("fourth extend admitted")
	}
	budget.refund("real-share")
	if !budget.take("real-share") {
		t.Fatal("failed-send slot not returned")
	}
	now = now.Add(time.Hour)
	if !budget.take("real-share") {
		t.Fatal("hourly budget did not expire")
	}
}
