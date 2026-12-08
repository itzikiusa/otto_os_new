package app

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRunTelemetrySetupFailureJoinsDaemonBeforeStartingWaiter(t *testing.T) {
	daemon := newTestDaemon()
	daemon.announce()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	called := false
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Daemon: daemon, Assets: testAssets, NativeTelemetry: true, Shell: testShell{run: func(context.Context, Boot) error { called = true; return nil }}})
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "native telemetry requires the actual owned daemon bridge") {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("telemetry setup failure deadlocked while two waiters consumed daemon result")
	}
	wait(t, daemon.stopped)
	if called {
		t.Fatal("native shell started after required telemetry setup failed")
	}
}
