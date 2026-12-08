package nativebridge

import (
	"otto/internal/desktop/bridge"
	"testing"
)

func TestHostOwnedAPIOriginPropagatesAcrossViewsAndDocuments(t *testing.T) {
	host, err := newHostWithOptions(bridge.Services{}, nil, HostOptions{APIOrigin: "http://127.0.0.1:49153"})
	if err != nil {
		t.Fatal(err)
	}
	for id, label := range map[uint64]string{1: "main", 2: "otto-pane-main"} {
		target, err := host.register(id, label, "wails://wails")
		if err != nil {
			t.Fatal(err)
		}
		assert := func() {
			t.Helper()
			metadata, err := host.contextFor(target)
			if err != nil {
				t.Fatal(err)
			}
			if metadata.APIOrigin != "http://127.0.0.1:49153" {
				t.Fatalf("lost host API origin: %#v", metadata)
			}
		}
		assert()
		target, err = host.documentReady(NativeMessage{ViewID: id, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"})
		if err != nil {
			t.Fatal(err)
		}
		assert()
		if err = host.revoke(id, target.Generation); err != nil {
			t.Fatal(err)
		}
		target, err = host.register(id, label, "wails://wails")
		if err != nil {
			t.Fatal(err)
		}
		assert()
	}
}
func TestAPIOriginRejectsCredentialsPathsQueriesFragmentsAndInvalidOrigins(t *testing.T) {
	for _, origin := range []string{"ftp://example.com", "http://", "http://user:secret@example.com", "http://example.com/api", "http://example.com/", "http://example.com?token=x", "http://example.com#x", "http://example.com:", "http://example.com:65536", "not-an-origin"} {
		t.Run(origin, func(t *testing.T) {
			if _, err := NewWithOptions(bridge.Services{}, nil, HostOptions{APIOrigin: origin}); err == nil {
				t.Fatal("accepted invalid API origin")
			}
		})
	}
	host, err := newHostWithOptions(bridge.Services{}, nil, HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	target, err := host.register(1, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := host.contextFor(target)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.APIOrigin != "" {
		t.Fatal("invented API origin for bridge-only fixture")
	}
}
