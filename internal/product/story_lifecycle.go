package product

import (
	"context"
	"sync"

	"otto/internal/core"
)

// The registry retains only live guards and admission waiters. A returned cancel
// channel, like the source CancelSignal clone, does not retain the Story itself.
var storyRegistry = struct {
	sync.Mutex
	states map[string]*storyState
}{states: make(map[string]*storyState)}

type storyState struct {
	refs                    int // storyRegistry lock
	mu                      sync.Mutex
	readers, waitingWriters int
	writer                  bool
	changed                 chan struct{}
	cancel                  chan struct{}
	canceled                bool
}

func retainStory(id string) *storyState {
	storyRegistry.Lock()
	defer storyRegistry.Unlock()
	s := storyRegistry.states[id]
	if s == nil {
		s = &storyState{changed: make(chan struct{}), cancel: make(chan struct{})}
		storyRegistry.states[id] = s
	}
	s.refs++
	return s
}
func releaseStory(id string, s *storyState) {
	storyRegistry.Lock()
	defer storyRegistry.Unlock()
	s.refs--
	if s.refs == 0 && storyRegistry.states[id] == s {
		delete(storyRegistry.states, id)
	}
}
func (s *storyState) notify() { close(s.changed); s.changed = make(chan struct{}) }
func (s *storyState) acquire(ctx context.Context, write bool) error {
	s.mu.Lock()
	if write {
		s.waitingWriters++
		if !s.canceled {
			s.canceled = true
			close(s.cancel)
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			if write {
				s.waitingWriters--
				s.notify()
			}
			s.mu.Unlock()
			return err
		}
		if !s.writer && ((write && s.readers == 0) || (!write && s.waitingWriters == 0)) {
			if write {
				s.waitingWriters--
				s.writer = true
			} else if s.canceled {
				s.mu.Unlock()
				return core.Error{Kind: core.Conflict, Detail: "story is being deleted"}
			} else {
				s.readers++
			}
			s.mu.Unlock()
			return nil
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
		s.mu.Lock()
	}
}
func (s *storyState) unlock(write bool) {
	s.mu.Lock()
	if write {
		s.writer = false
	} else {
		s.readers--
	}
	s.notify()
	s.mu.Unlock()
}

type StoryTurn struct {
	once  sync.Once
	id    string
	state *storyState
}

// ClaimStoryTurn admits a reader through the final publication write. Callers
// must reload the story/thread after admission, before starting actual work.
func ClaimStoryTurn(ctx context.Context, id string) (*StoryTurn, error) {
	s := retainStory(id)
	if err := s.acquire(ctx, false); err != nil {
		releaseStory(id, s)
		return nil, err
	}
	return &StoryTurn{id: id, state: s}, nil
}
func (g *StoryTurn) Close() {
	if g != nil {
		g.once.Do(func() { g.state.unlock(false); releaseStory(g.id, g.state) })
	}
}

type StoryDeletion struct {
	once  sync.Once
	id    string
	state *storyState
}

// BeginStoryDelete cancels current turns before waiting for their final writes.
// A queued deletion bars new readers; cancellation of this wait does not revoke
// the cancellation already observed by existing owners.
func BeginStoryDelete(ctx context.Context, id string) (*StoryDeletion, error) {
	s := retainStory(id)
	if err := s.acquire(ctx, true); err != nil {
		releaseStory(id, s)
		return nil, err
	}
	return &StoryDeletion{id: id, state: s}, nil
}
func (g *StoryDeletion) Close() {
	if g != nil {
		g.once.Do(func() { g.state.unlock(true); releaseStory(g.id, g.state) })
	}
}
func StoryCancellation(id string) <-chan struct{} {
	s := retainStory(id)
	signal := s.cancel
	releaseStory(id, s)
	return signal
}
