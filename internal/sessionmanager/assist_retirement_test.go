package sessionmanager

import (
	"context"
	"errors"
	"testing"
)

func TestSessionRetirementJoinsOriginalHandleAndRetainsFailures(t *testing.T) {
	killed, waited := 0, 0
	failure := errors.New("original wait failed")
	r := &SessionRetirement{kill: func() error { killed++; return nil }, wait: func(context.Context) error { waited++; return failure }}
	if err := r.Retire(context.Background()); !errors.Is(err, failure) {
		t.Fatal("lost original wait failure", err)
	}
	if killed != 1 || waited != 1 {
		t.Fatal(killed, waited)
	}
	r.wait = func(context.Context) error { waited++; return nil }
	if err := r.Retire(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.Retire(context.Background()); err != nil {
		t.Fatal(err)
	}
	if killed != 2 || waited != 2 {
		t.Fatal("successful retirement was not idempotent", killed, waited)
	}
}
func TestSessionRetirementKillFailureIsNotWaitSuccess(t *testing.T) {
	failure := errors.New("original kill failed")
	r := &SessionRetirement{kill: func() error { return failure }, wait: func(context.Context) error { t.Fatal("wait after failed kill"); return nil }}
	if err := r.Retire(context.Background()); !errors.Is(err, failure) {
		t.Fatal(err)
	}
}

func TestSessionRetirementConcurrentCallerDeadlineDoesNotLoseOwner(t *testing.T) {
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	r := &SessionRetirement{kill: func() error { return nil }, wait: func(context.Context) error { close(entered); <-release; return nil }}
	go func() { done <- r.Retire(context.Background()) }()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Retire(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := r.Retire(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSessionRetirementWaitFailureNeverSetsJoinedReceipt(t *testing.T) {
	r := &SessionRetirement{kill: func() error { return nil }, wait: func(context.Context) error { return errors.New("unproved") }}
	if err := r.Retire(context.Background()); err == nil {
		t.Fatal("lost wait failure")
	}
	if r.Joined() {
		t.Fatal("unproved retirement marked joined")
	}
}
