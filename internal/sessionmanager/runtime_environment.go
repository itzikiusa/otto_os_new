package sessionmanager

import (
	"otto/internal/transcript"
	"strings"
)

// RuntimeEnvironment captures only the process configuration read by session
// isolation and transcript selection. It is trusted constructor data, never
// remote session metadata. A nil Options.RuntimeEnvironment keeps the current
// ambient defaults; an explicit snapshot is copied before New returns.
type RuntimeEnvironment struct {
	E2E             string
	TranscriptRoots string
	CodexHome       *string
}

func cloneRuntimeEnvironment(source *RuntimeEnvironment) *RuntimeEnvironment {
	if source == nil {
		return nil
	}
	captured := *source
	if source.CodexHome != nil {
		home := *source.CodexHome
		captured.CodexHome = &home
	}
	return &captured
}

// The callback is evaluated only for the existing nil-default path.
func runtimeE2E(captured *RuntimeEnvironment, ambient func() string) string {
	if captured != nil {
		return captured.E2E
	}
	return ambient()
}

func (m *Manager) transcriptEnvironment() transcript.RootsEnv {
	if m.runtimeEnvironment == nil {
		return transcript.RootsEnvFromProcess()
	}
	captured := m.runtimeEnvironment
	// Match RootsEnvFromProcess: an empty CODEX_HOME is unset. Return a fresh
	// pointer so the captured option cannot escape through this value either.
	var home *string
	if captured.CodexHome != nil && *captured.CodexHome != "" {
		value := *captured.CodexHome
		home = &value
	}
	return transcript.RootsEnv{Explicit: captured.TranscriptRoots, Isolated: runtimeIsolation(captured.E2E), CodexHome: home}
}

func runtimeIsolation(raw string) bool {
	raw = strings.TrimSpace(raw)
	return raw == "1" || strings.EqualFold(raw, "true")
}
