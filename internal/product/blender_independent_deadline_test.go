package product

import (
	"context"
	"errors"
	"syscall"
	"testing"
	"time"
)

func TestIndependentBlenderCancelUnprovedStopMustNotLoseDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	observed := make(chan struct{})
	stopCalled := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- blenderWaitOwned(ctx, func() (bool, error) {
			select {
			case <-observed:
				return true, nil
			default:
				return false, nil
			}
		}, func() error { close(stopCalled); return blenderOwnershipError{syscall.EPERM} }, func() error { return nil })
	}()
	cancel()
	<-stopCalled
	blocked := false
	select {
	case err := <-done:
		if !errors.Is(err, syscall.EPERM) {
			t.Errorf("ownership error lost: %v", err)
		}
	case <-time.After(150 * time.Millisecond):
		blocked = true
	}
	close(observed)
	if blocked {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("private observer cleanup did not join")
		}
		t.Error("cancelled executor waited on blocked observer after ownership-unproved stop; deadline unbounded")
	}
}
