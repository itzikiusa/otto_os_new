package product

import (
	"context"
	"errors"
	"os"
	"otto/internal/identity"
	"sync"
	"syscall"
	"testing"
	"time"
)

type retryBlenderExecutor struct {
	blenderMock
	mu      sync.Mutex
	failure error
	closes  int
	dir     string
}

func (r *retryBlenderExecutor) Close(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closes++
	return r.failure
}
func TestBlenderUnprovedExecutorCloseRetryJoinsBeforeResourceCleanup(t *testing.T) {
	m := &retryBlenderExecutor{failure: syscall.EPERM}
	m.run = func(_ context.Context, c BlenderCommand) (BlenderOutput, error) {
		m.mu.Lock()
		m.dir = c.Dir
		m.mu.Unlock()
		return BlenderOutput{}, blenderOwnershipError{syscall.EPERM}
	}
	s, story, attachment, _ := blenderFixture(t, &m.blenderMock)
	s.options.Executor = m
	id, e := s.Render(context.Background(), identity.User{ID: "owner", IsRoot: true}, story.ID, attachment.ID)
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(time.Second)
	for {
		j, _ := s.registry.get(id)
		if j.FinishedAt != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("render not settled")
		}
		time.Sleep(time.Millisecond)
	}
	s.wg.Wait()
	m.mu.Lock()
	dir := m.dir
	m.mu.Unlock()
	if _, e = os.Stat(dir); e != nil {
		t.Fatal("unproved workdir removed", e)
	}
	if e = s.Close(context.Background()); !errors.Is(e, syscall.EPERM) {
		t.Fatal(e)
	}
	m.mu.Lock()
	closes := m.closes
	m.failure = nil
	m.mu.Unlock()
	if closes != 1 {
		t.Fatal("executor cleanup was not retried before declaring owner closed", closes)
	}
	s.registry.mu.Lock()
	held := s.registry.permits == 1 && s.registry.admitted[attachment.ID]
	s.registry.mu.Unlock()
	if !held {
		t.Fatal("failed cleanup released domain lease")
	}
	if e = s.Close(context.Background()); e != nil {
		t.Fatal("successful original-owner retry remained poisoned", e)
	}
	s.registry.mu.Lock()
	released := s.registry.permits == 0 && !s.registry.admitted[attachment.ID]
	s.registry.mu.Unlock()
	if !released {
		t.Fatal("joined cleanup failed to release permit and attachment claim")
	}
	if _, e = os.Stat(dir); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("joined owned workdir remains", e)
	}
}
