package sessionmanager

import (
	"otto/internal/meta"
	"testing"
)

func TestProviderCapturesSessionIDUsesActualSharedRegistry(t *testing.T) {
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	manager := &Manager{providers: registry}
	type capturePolicy interface{ ProviderCapturesSessionID(string) bool }
	policy, ok := any(manager).(capturePolicy)
	if !ok {
		t.Fatal("bridge has no access to actual shared registry late-capture capability")
	}
	for _, name := range []string{"claude", "codex", "agy", "shell", "missing"} {
		if got, want := policy.ProviderCapturesSessionID(name), registry.CapturesSessionID(name); got != want {
			t.Fatal("late capture classification bypassed actual shared registry", name, got, want)
		}
	}
}

func TestRecoveryProcessStatePreservesOriginalDeferredLedger(t *testing.T) {
	manager := &Manager{deferred: map[string]string{"pending": "original-owner.socket"}}
	pending := manager.RecoveryProcessState("pending")
	absent := manager.RecoveryProcessState("absent")
	if !pending.Deferred || pending.HandlePresent || pending.PositivelyExited || absent != (RecoveryProcessState{}) {
		t.Fatal("original deferred/handle state misclassified", pending, absent)
	}
}
