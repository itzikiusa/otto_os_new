package sessionmanager

import (
	"otto/internal/meta"
	"slices"
	"testing"
)

func TestProviderNamesUsesEnabledActualRegistry(t *testing.T) {
	r := meta.NewRegistry(nil, meta.Host{})
	m := &Manager{providers: r}
	if !slices.Contains(m.ProviderNames(), "claude") {
		t.Fatal(m.ProviderNames())
	}
	r.SetDisabled([]string{"claude", "unknown"})
	if slices.Contains(m.ProviderNames(), "claude") || slices.Contains(m.ProviderNames(), "unknown") {
		t.Fatal(m.ProviderNames())
	}
	got := m.ProviderNames()
	got[0] = "mutated"
	if slices.Contains(m.ProviderNames(), "mutated") {
		t.Fatal("borrowed registry state")
	}
}
