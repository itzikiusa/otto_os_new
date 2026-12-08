package automation

import (
	"context"
	"sync"
)

// A generation owns the outer controller and every worker which can outlive
// its bounded observation. Its parent reservation remains live while adding
// descendants, so refs cannot reach zero before the last possible addition.
// All mutable fields are protected by service.mu, also used by WaitRetired.
type goalGeneration struct {
	service *GoalService
	id      string
	refs    int
	done    chan struct{}
}

// trackGoalLocked reserves the newly admitted outer controller. It does not
// change the current registry handle or ActiveLoops' outer-controller count.
func (s *GoalService) trackGoalLocked(id string, h *GoalControl) {
	g := &goalGeneration{service: s, id: id, refs: 1, done: make(chan struct{})}
	h.retirement = g
	if s.retiring == nil {
		s.retiring = map[string]map[*goalGeneration]struct{}{}
	}
	if s.retiring[id] == nil {
		s.retiring[id] = map[*goalGeneration]struct{}{}
	}
	s.retiring[id][g] = struct{}{}
}
func (g *goalGeneration) retain() {
	g.service.mu.Lock()
	defer g.service.mu.Unlock()
	if g.refs <= 0 {
		panic("goal worker added after generation retirement")
	}
	g.refs++
}
func (g *goalGeneration) release() {
	s := g.service
	s.mu.Lock()
	defer s.mu.Unlock()
	g.refs--
	if g.refs < 0 {
		panic("goal generation reservation released twice")
	}
	if g.refs == 0 {
		delete(s.retiring[g.id], g)
		if len(s.retiring[g.id]) == 0 {
			delete(s.retiring, g.id)
		}
		close(g.done)
	}
}
func reserveGoalWorker(owner *sync.WaitGroup, h *GoalControl) func() {
	if h.retirement != nil {
		h.retirement.retain()
	}
	owner.Add(1)
	return func() {
		if h.retirement != nil {
			h.retirement.release()
		}
		owner.Done()
	}
}
func (s *GoalService) finishGoalWorker(h *GoalControl) {
	if h.retirement != nil {
		h.retirement.release()
	}
	s.workers.Done()
}

// WaitRetired passively joins all admitted generations of one loop, including
// late budget/executor cleanup after outer-controller or registry removal.
// It performs no Stop, row mutation, polling or cancellation of other work.
// A future Start after the observed empty set is a new admission, not fenced
// by this read-only join; callers must fence their own producer admission.
func (s *GoalService) WaitRetired(ctx context.Context, id string) error {
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		s.mu.Lock()
		var done <-chan struct{}
		for g := range s.retiring[id] {
			done = g.done
			break
		}
		s.mu.Unlock()
		if done == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
}

// Retired is the nonblocking snapshot of the same actual-generation join
// boundary. It is suitable for pruning already-terminal owner records without
// delaying unrelated scans. It neither cancels work nor fences a future Start.
func (s *GoalService) Retired(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.retiring[id]) == 0
}
