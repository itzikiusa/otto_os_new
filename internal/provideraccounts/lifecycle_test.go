package provideraccounts

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCloseRetainsCanceledStatusWorkerUntilJoined(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	r := New(Options{DataDir: t.TempDir(), Accounts: &fakeRepo{}, Program: func(string) (string, bool) { return "private-unused", true }, Inherited: func(string) (string, bool) { return "", false }, Run: func(ctx context.Context, _ CommandSpec) (ProcessOutput, error) {
		close(entered)
		<-release
		return ProcessOutput{}, ctx.Err()
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _, _ = r.Status(ctx, "alice", "A") }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("status worker not started")
	}
	cancel()
	<-done
	deadline, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if err := r.Close(deadline); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("unjoined status worker reported joined", err)
	}
	close(release)
	if err := r.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Status(context.Background(), "alice", "A"); err == nil {
		t.Fatal("closed runtime admitted status")
	}
}
