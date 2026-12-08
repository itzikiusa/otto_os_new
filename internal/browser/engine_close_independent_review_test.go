package browser

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestIndependentEngineCloseRetriesUnprovedServiceCleanup(t *testing.T) {
	transient := errors.New("private original service not yet joined")
	calls := 0
	owner := &ownedBrowserService{close: func() error {
		calls++
		if calls == 1 {
			return transient
		}
		return nil
	}}
	h := &EngineHandle{ctx: context.Background(), cancel: func() {}, slot: owner}
	if e := h.Close(); !errors.Is(e, transient) {
		t.Fatalf("first Close lost original join failure: %v", e)
	}
	if e := h.Close(); e != nil {
		t.Fatalf("later Close could not retry original cleanup (calls=%d, retained=%v): %v", calls, h.slot == owner, e)
	}
	if calls != 2 {
		t.Fatalf("original cleanup not retried: %d", calls)
	}
	if e := h.Close(); e != nil || calls != 2 {
		t.Fatalf("successful join must be final: calls=%d err=%v", calls, e)
	}
}
func TestIndependentEngineCloseRetriesFailedIdleRetirement(t *testing.T) {
	calls := 0
	owner := &ownedBrowserService{close: func() error {
		calls++
		if calls == 1 {
			return errors.New("private idle cleanup incomplete")
		}
		return nil
	}}
	h := &EngineHandle{ctx: context.Background(), cancel: func() {}, slot: owner}
	if !h.stopIfIdle(time.Now(), 0) {
		t.Fatal("idle service not retired")
	}
	if e := h.Close(); e != nil {
		t.Fatal(e)
	}
	if calls != 2 {
		t.Fatalf("failed idle cleanup owner lost: calls=%d", calls)
	}
}
func TestIndependentEngineCloseRetainsCanceledCreationCleanup(t *testing.T) {
	h, e := NewEngineHandle(handleOptions(t))
	if e != nil {
		t.Fatal(e)
	}
	request, cancel := context.WithCancel(context.Background())
	calls := 0
	h.factory = func(context.Context) (*ownedBrowserService, error) {
		cancel()
		return &ownedBrowserService{close: func() error {
			calls++
			if calls == 1 {
				return errors.New("private canceled creation cleanup incomplete")
			}
			return nil
		}}, nil
	}
	if _, e = h.PageShared(request, "w", "https://never-contact.invalid", false); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e = h.Close(); e != nil {
		t.Fatal(e)
	}
	if calls != 2 {
		t.Fatalf("canceled creation cleanup owner lost: calls=%d", calls)
	}
}
func TestIndependentEngineCloseConcurrentRetryJoinsOriginalOnce(t *testing.T) {
	calls := 0
	owner := &ownedBrowserService{close: func() error {
		calls++
		if calls == 1 {
			return errors.New("private first attempt incomplete")
		}
		return nil
	}}
	h := &EngineHandle{ctx: context.Background(), cancel: func() {}, slot: owner}
	if e := h.Close(); e == nil {
		t.Fatal("initial join unexpectedly succeeded")
	}
	var joined sync.WaitGroup
	for range 20 {
		joined.Add(1)
		go func() {
			defer joined.Done()
			if e := h.Close(); e != nil {
				t.Error(e)
			}
		}()
	}
	joined.Wait()
	if calls != 2 {
		t.Fatalf("concurrent retry cleanup calls=%d", calls)
	}
}
