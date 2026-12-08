package dbviewer

import (
	"context"
	"sync"
)

// Close stops admission and joins owned operations before the host closes the
// syntax client or state store. A canceled observer never stops cleanup; a join
// deadline is returned as an error rather than being reported as completion.
func (s *Service) Close(ctx context.Context) error {
	s.shutdownOnce.Do(func() {
		_, anchor, _ := s.operations.admit(context.Background())
		joined := s.operations.closeAdmission()
		s.lifecycles.mu.Lock()
		s.lifecycles.closed = true
		ids := make([]string, 0, len(s.lifecycles.entries))
		for id := range s.lifecycles.entries {
			ids = append(ids, id)
		}
		s.lifecycles.mu.Unlock()
		s.multiRuns.mu.Lock()
		jobs := []*multiRunJob{}
		for _, j := range s.multiRuns.jobs {
			jobs = append(jobs, j)
		}
		s.multiRuns.mu.Unlock()
		for _, j := range jobs {
			_, _ = s.MultiRunCancel(j.user, true, j.id)
		}
		go func() {
			defer close(s.shutdownDone)
			work := make(chan string)
			var group sync.WaitGroup
			for range min(8, len(ids)) {
				group.Add(1)
				go func() {
					defer group.Done()
					for id := range work {
						_ = s.CloseConnection(context.Background(), id)
					}
				}()
			}
			for _, id := range ids {
				work <- id
			}
			close(work)
			group.Wait()
			anchor.release()
			<-joined
		}()
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.shutdownDone:
		return nil
	}
}
