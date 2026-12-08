package sessionmanager

import (
	"testing"
)

func TestUsesHomeObservesExactCapturedRootWithoutCanonicalization(t *testing.T) {
	var absent *Manager
	if absent.UsesHome("/owned/home") {
		t.Fatal("nil manager matched")
	}
	m := &Manager{options: Options{Home: "/owned/home"}}
	if !m.UsesHome("/owned/home") {
		t.Fatal("actual captured root refused")
	}
	for _, other := range []string{"", "/other/home", "/owned/home/", "/owned/./home", "/owned/else/../home", "/private/owned/home"} {
		if m.UsesHome(other) {
			t.Fatalf("nonexact root matched %q", other)
		}
	}
}
