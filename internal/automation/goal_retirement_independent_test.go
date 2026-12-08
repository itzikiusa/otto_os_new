package automation

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// This unit exercises only the actual generation/refcount boundary. The separate
// real-manager PreSpawn test proves the production executor reaches that boundary.
func TestReviewGoalRetirementWaiterIncludesReplacementBeforeOldRelease(t *testing.T) {
	s := &GoalService{}
	first, second := NewGoalControl(), NewGoalControl()
	s.mu.Lock()
	s.trackGoalLocked("owned", first)
	s.workers.Add(1)
	s.mu.Unlock()
	var firstOnce, secondOnce sync.Once
	finishFirst := func() { firstOnce.Do(func() { s.finishGoalWorker(first) }) }
	finishSecond := func() { secondOnce.Do(func() { s.finishGoalWorker(second) }) }
	defer finishFirst()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.WaitRetired(ctx, "owned") }()
	s.mu.Lock()
	s.trackGoalLocked("owned", second)
	s.workers.Add(1)
	s.mu.Unlock()
	defer finishSecond()
	finishFirst()
	if s.Retired("owned") {
		t.Fatal("old release erased replacement generation")
	}
	select {
	case e := <-done:
		t.Fatal("waiting join returned while replacement remained", e)
	case <-time.After(20 * time.Millisecond):
	}
	finishSecond()
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("last generation did not wake existing waiter")
	}
	if !s.Retired("owned") || len(s.retiring) != 0 {
		t.Fatal("retired generation keys retained")
	}
	s.workers.Wait()
	if first.Cancel.Load() || second.Cancel.Load() {
		t.Fatal("passive join changed source policy")
	}
}
func TestReviewGoalRetirementLateDescendantSurvivesOuterAndParentRelease(t *testing.T) {
	s := &GoalService{}
	h := NewGoalControl()
	s.mu.Lock()
	s.trackGoalLocked("owned", h)
	s.workers.Add(1)
	s.mu.Unlock()
	child := reserveGoalWorker(&s.workers, h)
	s.finishGoalWorker(h)
	if s.Retired("owned") {
		t.Fatal("outer return erased a live descendant")
	}
	grandchild := reserveGoalWorker(&s.workers, h)
	child()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e := s.WaitRetired(ctx, "owned"); !errors.Is(e, context.DeadlineExceeded) {
		grandchild()
		t.Fatal("parent return erased a late descendant", e)
	}
	if s.Retired("owned") {
		grandchild()
		t.Fatal("late descendant snapshot falsely retired")
	}
	grandchild()
	if e := s.WaitRetired(context.Background(), "owned"); e != nil {
		t.Fatal(e)
	}
	if !s.Retired("owned") || len(s.retiring) != 0 {
		t.Fatal("last descendant left generation state")
	}
	s.workers.Wait()
}
