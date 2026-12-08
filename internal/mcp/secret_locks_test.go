package mcp

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSourceSecretWritersSharePerServerLockAndCancelWaiters(t *testing.T) {
	service := &Service{}
	held, err := service.LockSecrets(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	otherSurface := service
	other, err := otherSurface.LockSecrets(context.Background(), "s2")
	if err != nil {
		t.Fatal(err)
	}
	other.Release()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if lease, err := otherSurface.LockSecrets(ctx, "s1"); !errors.Is(err, context.DeadlineExceeded) || lease != nil {
		t.Fatal("same-server writer did not wait/cancel", err)
	}
	held.Release()
	held.Release()
	later, err := otherSurface.LockSecrets(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	later.Release()
	canceled, stop := context.WithCancel(context.Background())
	stop()
	if lease, err := service.LockSecrets(canceled, "s1"); !errors.Is(err, context.Canceled) || lease != nil {
		t.Fatal("canceled writer acquired authority", err)
	}
	service.secretLocks.mu.Lock()
	defer service.secretLocks.mu.Unlock()
	if len(service.secretLocks.entries) != 0 {
		t.Fatal("idle secret lock entries retained indefinitely", len(service.secretLocks.entries))
	}
}
