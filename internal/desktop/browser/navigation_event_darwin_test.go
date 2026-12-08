//go:build darwin && cgo

package browser

import "testing"

func TestNewWindowPolicyValidatesWithoutDispatchingBrowserURL(t *testing.T) {
	owner := nativeSequence.Add(1)
	platform := &browserPlatform{backend: &Backend{}, wake: make(chan struct{}, 1)}
	nativeOwners.Store(owner, platform)
	t.Cleanup(func() { nativeOwners.Delete(owner) })

	for _, tc := range []struct {
		url     string
		allowed bool
	}{
		{"http://127.0.0.1:1234/popup", true},
		{"https://example.invalid/", true},
		{"about:blank", true},
		{"file:///fixture", false},
		{"javascript:void(0)", false},
		{"about:config", false},
		{"http://[::::]/", false},
		{"http://127.0.0.1:65536/popup", false},
		{"", false},
	} {
		if got := browserNewWindowAllowed(owner, tc.url); got != tc.allowed {
			t.Errorf("new-window URL policy for %q = %v, want %v", tc.url, got, tc.allowed)
		}
	}
	if browserNewWindowAllowed(0, "http://127.0.0.1/popup") {
		t.Fatal("unregistered owner was authorized")
	}
	platform.closed.Store(true)
	if browserNewWindowAllowed(owner, "http://127.0.0.1/popup") {
		t.Fatal("closed native platform was authorized")
	}
	platform.closed.Store(false)
	platform.backend.closed.Store(true)
	if browserNewWindowAllowed(owner, "http://127.0.0.1/popup") {
		t.Fatal("closed backend was authorized")
	}
	if len(platform.events) != 0 || len(platform.wake) != 0 {
		t.Fatalf("new-window validation touched the app event queue: %+v", platform.events)
	}
}

func TestBrowserNavigationAndPopupDispatchRemainDistinct(t *testing.T) {
	owner := nativeSequence.Add(1)
	platform := &browserPlatform{backend: &Backend{}, wake: make(chan struct{}, 1)}
	nativeOwners.Store(owner, platform)
	t.Cleanup(func() { nativeOwners.Delete(owner) })

	if !queueBrowserEvent(owner, "main", "opener", "http://127.0.0.1:1234/next", false) {
		t.Fatal("same-frame navigation was not queued")
	}
	if !queueBrowserEvent(owner, "main", "opener", "http://127.0.0.1:1234/popup", true) {
		t.Fatal("native create delegate event was not queued")
	}
	if queueBrowserEvent(owner, "main", "opener", "file:///fixture", true) {
		t.Fatal("disallowed popup was queued")
	}
	want := []browserEvent{
		{owner: "main", id: "opener", url: "http://127.0.0.1:1234/next"},
		{owner: "main", id: "opener", url: "http://127.0.0.1:1234/popup", popup: true},
	}
	if len(platform.events) != len(want) {
		t.Fatalf("wrong dispatch count: %+v", platform.events)
	}
	for i, event := range platform.events {
		if event != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, event, want[i])
		}
	}
}
