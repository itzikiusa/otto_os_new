package clickhouse

import (
	"context"
	"testing"
	"testing/synctest"
)

func TestNativeCLIArtifactCallbackJoinPrecedesDescriptorReleaseAndStartReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
		released := false
		// A cancellation worker may still be scheduled after its file.Close body.
		// Hold the original worker itself, not a replacement closing attempt.
		go func() {
			defer close(returned)
			defer func() { released = true }()
			join := nativeCLICancelCallback(ctx, func() { close(entered); <-release })
			defer join()
			cancel()
			<-entered
		}()
		<-entered
		synctest.Wait()
		select {
		case <-returned:
			close(release)
			t.Fatal("artifact verification returned before original cancellation callback joined")
		default:
		}
		if released {
			close(release)
			t.Fatal("outer descriptor release ran before original callback joined")
		}
		close(release)
		synctest.Wait()
		select {
		case <-returned:
		default:
			t.Fatal("artifact verification did not observe original callback completion")
		}
		if !released {
			t.Fatal("outer descriptor release did not run after callback join")
		}
	})
}
