package agenttasksnudge

import (
	"context"
	"errors"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"time"
)

type received struct {
	event events.Event
	err   error
}

func (s *Service) start() {
	rx := s.events.Subscribe()
	s.loops.Add(1)
	go func() {
		defer s.loops.Done()
		defer rx.Close()
		ctx, cancel := context.WithCancel(s.ctx)
		defer cancel()
		incoming := make(chan received)
		readerDone := make(chan struct{})
		go func() {
			defer close(readerDone)
			for {
				e, err := rx.Recv(ctx)
				select {
				case incoming <- received{e, err}:
				case <-ctx.Done():
					return
				}
				if err != nil {
					var lag *events.LaggedError
					if !errors.As(err, &lag) {
						return
					}
				}
			}
		}()
		defer func() { cancel(); <-readerDone }()
		next := time.Now().Add(s.tick)
		timer := time.NewTimer(time.Until(next))
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case got := <-incoming:
				if got.err != nil {
					var lag *events.LaggedError
					if errors.As(got.err, &lag) {
						continue
					}
					return
				}
				pending := false
				switch ev := got.event.(type) {
				case events.SessionStatus:
					switch ev.Status {
					case sessionmodel.Working:
						s.noteWorking(ev.SessionID)
						pending = s.sweepSession(ctx, ev.SessionID)
					case sessionmodel.Idle, sessionmodel.Running:
						pending = s.sweepSession(ctx, ev.SessionID)
					case sessionmodel.Exited, sessionmodel.Reconnectable:
						s.forget(ev.SessionID)
					}
				case events.SessionRemoved:
					s.forget(ev.SessionID)
				}
				if pending {
					next = earlier(next, time.Now().Add(s.tick))
				}
			case <-s.wake:
				next = earlier(next, time.Now().Add(s.tick))
			case <-timer.C:
				period := s.idle
				if s.sweepAll(ctx) {
					period = s.tick
				}
				next = time.Now().Add(period)
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(max(time.Duration(0), time.Until(next)))
		}
	}()
}
func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
