//go:build darwin

package daemon

import (
	"context"
	"otto/internal/telemetrycollector"
	"testing"
)

func TestOwnedChildNativePeerReadinessRequiresActualListenerLifecycle(t *testing.T) {
	f := newDesktopRuntimeFixture(t, telemetrycollector.HostModeNativePending)
	runtime, err := newDesktopPeerRuntime(context.Background(), f.telemetry, f.options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	proof, ok := any(runtime).(interface{ ListenerReady() bool })
	if !ok {
		t.Fatal("actual native peer runtime exposes no bound-listener lifecycle evidence")
	}
	if proof.ListenerReady() {
		t.Fatal("mere native peer configuration counted as ready")
	}
	if err := runtime.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !proof.ListenerReady() {
		t.Fatal("actual native peer listener bind did not become ready")
	}
	// No peer admission is required here: parent can connect only after this
	// listener-bound child phase. Authenticated admission is a SEPARATE gate.
	if err := runtime.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if proof.ListenerReady() {
		t.Fatal("closed native peer listener retained readiness")
	}
}
