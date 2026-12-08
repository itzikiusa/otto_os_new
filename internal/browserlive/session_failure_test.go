package browserlive

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestLiveSessionFailedInterceptionClosesIsolatedTarget(t *testing.T) {
	f := newSessionFixture(t)
	f.process.BrowserFetch = false
	f.mu.Lock()
	f.failEnable = true
	f.mu.Unlock()
	s, e := CreateLiveSession(context.Background(), f.process, OpenParams{TabID: "failed", WorkspaceID: "w", OwnerID: "u", Profile: EphemeralProfile, Viewport: DefaultViewport()}, t.TempDir(), NoopHooks{}, SessionOptions{})
	if e == nil || s != nil || !strings.Contains(e.Error(), "cannot intercept this page's requests") {
		t.Fatal(s, e)
	}
	if f.count("Target.closeTarget") != 1 || f.count("Target.disposeBrowserContext") != 1 || f.process.SessionCount() != 0 {
		t.Fatal("failed enable leaked isolated context/target")
	}
}
func TestLiveSessionNavigationCDPErrorTextSource(t *testing.T) {
	f := newSessionFixture(t)
	s := newFixtureSession(t, f)
	url := "https://8.8.8.8/"
	for _, tc := range []struct {
		text string
		kind LiveErrorKind
	}{{"net::ERR_BLOCKED_BY_CLIENT", LiveBlocked}, {"net::ERR_NAME_NOT_RESOLVED", LiveEngine}} {
		f.mu.Lock()
		f.navigateError = tc.text
		f.mu.Unlock()
		var le *LiveError
		if e := s.Navigate(context.Background(), NavGoto, &url); !errors.As(e, &le) || le.Kind != tc.kind {
			t.Fatal(e)
		}
	}
}
