package insights

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"time"
)

const scanInterval = time.Minute
const hourlyGate = time.Hour

func (s *Service) Start() error {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return core.Error{Kind: core.Conflict, Detail: "insights service is shutting down"}
	}
	if s.started {
		s.mu.Unlock()
		return nil
	}
	s.started = true
	s.tasks.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.tasks.Done()
		var last time.Time
		for {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed || s.ctx.Err() != nil {
				return
			}
			if last.IsZero() || time.Since(last) >= hourlyGate {
				last = time.Now()
				s.tick(s.ctx, time.Now().UTC())
			}
			if sleep(s.ctx, scanInterval) {
				return
			}
		}
	}()
	return nil
}
func (s *Service) Tick(caller context.Context, now time.Time) error {
	ctx, done, e := s.admit(caller)
	if e != nil {
		return e
	}
	defer done()
	s.tick(ctx, now.UTC())
	return ctx.Err()
}
func (s *Service) tick(ctx context.Context, now time.Time) {
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	cfg := ReadConfig(s.dir)
	due := []string{}
	for _, kind := range allKinds {
		a, b := DuePeriod(kind, now)
		due = append(due, PeriodKey(kind, a, b))
	}
	s.attempts.RetainDue(due)
	for _, kind := range allKinds {
		if !cfg.Enabled(kind) {
			continue
		}
		a, b := DuePeriod(kind, now)
		if PeriodDone(s.dir, kind, a, b) {
			continue
		}
		s.mu.Lock()
		busy := s.flight[kind]
		s.mu.Unlock()
		if busy {
			continue
		}
		key := PeriodKey(kind, a, b)
		if !catchUpAllowed(s.dir, key) || !s.attempts.Admit(key) {
			continue
		}
		attempt := s.attempts.Count(key)
		s.mu.Lock()
		if s.closed || s.ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		s.flight[kind] = true
		s.tasks.Add(1)
		s.mu.Unlock()
		go func(kind Kind, key string, attempt uint32, start, end time.Time) {
			defer s.tasks.Done()
			defer func() { s.mu.Lock(); delete(s.flight, kind); s.mu.Unlock() }()
			id, e := s.run(s.ctx, kind, 1, dayOf(now), Scheduled)
			failure := ""
			if e != nil {
				failure = "the run couldn’t start: " + e.Error()
			} else if id == nil {
				failure = "the run couldn’t start: the insights skill is missing or no workspace can host it"
			}
			if id != nil {
				s.waitArchived(s.ctx, *id)
			}
			if s.ctx.Err() != nil {
				return
			}
			s.mu.Lock()
			delete(s.flight, kind)
			s.mu.Unlock()
			if PeriodDone(s.dir, kind, start, end) {
				writeScheduleStatus(s.dir, kind.Word(), nil)
				_, _ = s.o.Events.Publish(events.InsightReady{Period: kind.Word() + " " + start.Format("2006-01-02"), SessionID: id})
			} else {
				if failure == "" {
					failure = "the run ended without writing a report (is the provider signed in?)"
				}
				status := ScheduleAttempt{Period: key, Attempts: attempt, LastError: &failure, GaveUp: attempt >= 3, At: chronotime.Now()}
				writeScheduleStatus(s.dir, kind.Word(), &status)
			}
		}(kind, key, attempt, a, b)
	}
}
func (s *Service) waitArchived(ctx context.Context, id string) {
	deadline := time.Now().Add(runHardCap + runPoll)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		row, e := s.o.Manager.Get(ctx, id)
		if e != nil || row.Archived {
			return
		}
		if sleep(ctx, runPoll) {
			return
		}
	}
}
