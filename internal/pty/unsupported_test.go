//go:build (darwin || linux) && !cgo

package pty

import (
	"errors"
	"testing"
)

func TestUnsupportedObserverRefusesBeforeProcessCreation(t *testing.T) {
	// A missing program would otherwise produce a spawn error. The observer
	// requirement must win before any child process or PTY is opened.
	handle, err := Spawn(CommandSpec{Program: "/this-program-must-never-run"})
	if handle != nil || !errors.Is(err, ErrUnsupportedRuntime) {
		t.Fatalf("handle=%v error=%v", handle, err)
	}
}
