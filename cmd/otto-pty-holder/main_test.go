package main

import (
	"os"
	"testing"

	"otto/internal/pty"
)

func TestMinimalEntryRejectsUnknownModeBeforeStdinOrProfile(t *testing.T) {
	for _, args := range [][]string{nil, {"--version"}, {"daemon"}, {"mcp-tools"}} {
		if code := run(args); code != 2 {
			t.Fatalf("unknown entry code=%d args=%v", code, args)
		}
	}
}

func TestMinimalEntryUsesActualHolderMarkerGate(t *testing.T) {
	t.Setenv(pty.HolderEnv, "restore-scoped-absence")
	if err := os.Unsetenv(pty.HolderEnv); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"pty-holder"}); code != 2 {
		t.Fatalf("explicit holder without marker code=%d", code)
	}
}
