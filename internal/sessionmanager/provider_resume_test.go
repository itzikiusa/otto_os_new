package sessionmanager

import (
	"otto/internal/meta"
	"testing"
)

func TestProviderSupportsResumeUsesActualSharedRegistry(t *testing.T) {
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"custom": {Cmd: "/private/absent/never-execute", Args: []string{}, ResumeArgs: []string{"--resume", "{session_id}"}}}, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	manager := &Manager{providers: registry}
	for _, name := range []string{"claude", "codex", "shell", "custom", "missing"} {
		if got, want := manager.ProviderSupportsResume(name), registry.SupportsResume(name); got != want {
			t.Fatal("resume classification replaced actual shared registry", name, got, want)
		}
	}
}
