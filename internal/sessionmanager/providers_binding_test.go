package sessionmanager

import (
	"otto/internal/meta"
	"testing"
)

func TestUsesProvidersIsNilSafeExactAuthority(t *testing.T) {
	host := meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }}
	registry := meta.NewRegistry(nil, host)
	other := meta.NewRegistry(nil, host)
	manager := &Manager{providers: registry}
	if !manager.UsesProviders(registry) || manager.UsesProviders(other) || manager.UsesProviders(nil) || (*Manager)(nil).UsesProviders(registry) || (&Manager{}).UsesProviders(registry) {
		t.Fatal("provider registry identity")
	}
}
