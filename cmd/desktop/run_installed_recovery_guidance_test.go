package main

import (
	"errors"
	"strings"
	"testing"
)

func TestFormatInstalledStartupFailureAppendsRecoveryHintWithoutLeakingSecrets(t *testing.T) {
	markers := []string{
		"verify supplied artifact ottod: artifact content hash changed",
		"daemon/helper/UI index artifact missing",
		"unrecognized generation file",
		"invalid generation receipt",
		"recorded installed UI index is missing, empty or changed",
		"bundled ottod not found next to captured desktop executable: no such file",
	}
	const wantSuffix = "(recovery: reinstall Otto.app; no LaunchAgent or profile data was modified)"

	t.Setenv("OTTO_SECRET_PROBE", "super-secret-token-should-never-appear")

	for _, msg := range markers {
		got := formatInstalledStartupFailure(errors.New(msg))
		if !strings.Contains(got, msg) {
			t.Fatalf("lost original error %q in %q", msg, got)
		}
		if !strings.Contains(got, wantSuffix) {
			t.Fatalf("missing recovery hint for %q: got %q", msg, got)
		}
		if strings.Contains(got, "super-secret-token-should-never-appear") {
			t.Fatalf("secret leaked into formatted failure: %q", got)
		}
	}

	if got := formatInstalledStartupFailure(nil); !strings.Contains(got, "reinstall Otto.app") {
		t.Fatalf("nil error should still give safe fallback: got %q", got)
	}
	if got := formatInstalledStartupFailure(errors.New("plain context error")); got != "plain context error" {
		t.Fatalf("non-marker error unexpectedly rewritten: got %q", got)
	}
}
