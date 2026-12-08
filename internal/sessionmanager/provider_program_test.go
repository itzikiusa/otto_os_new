package sessionmanager

import (
	"otto/internal/meta"
	"testing"
)

func TestProviderProgramUsesExistingRegistry(t *testing.T) {
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(program string) bool { return program == "claude" }})
	manager := &Manager{providers: registry}
	for _, name := range []string{"claude", "codex", "shell", "missing"} {
		want, ok := registry.ProgramFor(name)
		got, found := manager.ProviderProgram(name)
		if got != want || found != ok {
			t.Fatal("provider program diverged from shared registry", name, found, ok)
		}
	}
}
