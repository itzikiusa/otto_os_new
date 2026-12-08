package app

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestSourceHomePrefersEnvironmentThenAccountFallback(t *testing.T) {
	for _, c := range []struct {
		home        string
		failure     error
		fallback    string
		fallbackErr error
		want        string
		calls       int
	}{
		{"/private/test-env", nil, "/private/test-account", nil, filepath.Join("/private/test-env", "Library/Logs/Otto/desktop-panic.log"), 0},
		{"", errors.New("HOME unset"), "/private/test-account", nil, filepath.Join("/private/test-account", "Library/Logs/Otto/desktop-panic.log"), 1},
		{"", nil, "/private/test-account", nil, filepath.Join("/private/test-account", "Library/Logs/Otto/desktop-panic.log"), 1},
		{"", errors.New("HOME unset"), "", errors.New("account unavailable"), "", 1},
	} {
		calls := 0
		got := desktopCrashLogPath(c.home, c.failure, func() (string, error) { calls++; return c.fallback, c.fallbackErr })
		if got != c.want || calls != c.calls {
			t.Fatalf("path %q calls%d want%q/%d", got, calls, c.want, c.calls)
		}
	}
}
