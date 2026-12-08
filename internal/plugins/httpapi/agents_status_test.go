//go:build darwin || linux

package httpapi

import (
	"strings"
	"syscall"
	"testing"
)

// Captured exit metadata only; these pure fixtures never start a process.
type pluginExitMetadata struct {
	code   int
	status any
}

func (s pluginExitMetadata) ExitCode() int { return s.code }
func (s pluginExitMetadata) Sys() any      { return s.status }
func TestSourcePluginCodexExitStatus(t *testing.T) {
	for _, tc := range []struct {
		metadata pluginExitMetadata
		want     string
	}{
		{pluginExitMetadata{5, syscall.WaitStatus(5 << 8)}, "exit status: 5"},
		{pluginExitMetadata{0, syscall.WaitStatus(0)}, "exit status: 0"},
		{pluginExitMetadata{-1, syscall.WaitStatus(syscall.SIGKILL)}, "signal: 9 (SIGKILL)"},
		{pluginExitMetadata{-1, syscall.WaitStatus(syscall.SIGSEGV) | 0x80}, "signal: 11 (SIGSEGV) (core dumped)"},
		{pluginExitMetadata{7, nil}, "exit status: 7"},
	} {
		if got := codexExitDisplay(tc.metadata); got != tc.want {
			t.Errorf("source ExitStatus %q want%q", got, tc.want)
		}
	}
}
func TestSourcePluginCodexFailureLossyUTF8AndCharacterCap(t *testing.T) {
	raw := append([]byte{0xff}, []byte(strings.Repeat("é", 400))...)
	want := "codex exec failed (exit status: 5): �" + strings.Repeat("é", 299)
	if got := codexFailureDetail("exit status: 5", raw); got != want {
		t.Fatal("source lossy UTF8 / first300 characters", got)
	}
}
