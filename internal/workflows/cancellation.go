package workflows

import (
	"context"
	"otto/internal/state"
	"sync"
)

type cancelNotice struct {
	id     string
	lagged bool
}
type cancelKey struct {
	db *state.Store
	id uint64
}

var cancellationHub = struct {
	sync.Mutex
	next      uint64
	receivers map[cancelKey]chan cancelNotice
}{receivers: map[cancelKey]chan cancelNotice{}}

func subscribeCancels(db *state.Store) (<-chan cancelNotice, func()) {
	cancellationHub.Lock()
	defer cancellationHub.Unlock()
	cancellationHub.next++
	key := cancelKey{db, cancellationHub.next}
	ch := make(chan cancelNotice, 64)
	cancellationHub.receivers[key] = ch
	return ch, func() { cancellationHub.Lock(); delete(cancellationHub.receivers, key); cancellationHub.Unlock() }
}
func announceCancel(db *state.Store, id string) {
	cancellationHub.Lock()
	defer cancellationHub.Unlock()
	for k, ch := range cancellationHub.receivers {
		if k.db != db {
			continue
		}
		select {
		case ch <- cancelNotice{id: id}:
		default:
		drain:
			for {
				select {
				case <-ch:
				default:
					break drain
				}
			}
			ch <- cancelNotice{lagged: true}
		}
	}
}
func (s *Service) noticeCanceled(ctx context.Context, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A notice for the retired driver must not cancel a newly enqueued Resume.
	if !s.o.Store.IsCanceled(ctx, id) {
		return
	}
	if cancel := s.active[id]; cancel != nil {
		cancel()
		return
	}
	next := s.queue[:0]
	for _, q := range s.queue {
		if q != id {
			next = append(next, q)
		}
	}
	s.queue = next
	delete(s.owned, id)
	delete(s.observations, id)
	delete(s.skips, id)
}
func (s *Service) watchCancels(notices <-chan cancelNotice, unsubscribe func()) {
	defer unsubscribe()
	for {
		select {
		case <-s.ctx.Done():
			return
		case n := <-notices:
			if n.lagged {
				s.mu.Lock()
				ids := make([]string, 0, len(s.owned))
				for id := range s.owned {
					ids = append(ids, id)
				}
				s.mu.Unlock()
				for _, id := range ids {
					s.noticeCanceled(s.ctx, id)
				}
			} else {
				s.noticeCanceled(s.ctx, n.id)
			}
		}
	}
}
