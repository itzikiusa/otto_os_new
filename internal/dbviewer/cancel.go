package dbviewer

import (
	"context"
	"strings"
	"time"

	"otto/internal/access"
)

type CancelStatus string

const (
	CancelCancelled    CancelStatus = "cancelled"
	CancelAborted      CancelStatus = "aborted"
	CancelNotRunning   CancelStatus = "not_running"
	CancelNotStoppable CancelStatus = "not_stoppable"
)

type CancelOutcome struct {
	Status CancelStatus `json:"status"`
}

func (s *Service) Cancel(ctx context.Context, connection, user, query string) (CancelOutcome, error) {
	if e := s.Authorize(ctx, connection, user, nil, "discover"); e != nil {
		return CancelOutcome{}, e
	}
	policy, e := s.access.policy(ctx, connection)
	if e != nil {
		return CancelOutcome{}, e
	}
	key := query
	if policy.Mode == access.Enforced {
		key = user + ":" + query
	}
	s.queryMu.Lock()
	entry := s.inFlight[key]
	if entry == nil || entry.connection != connection || entry.user != user {
		s.queryMu.Unlock()
		return CancelOutcome{CancelNotRunning}, nil
	}
	captured := entry.resolved.clone()
	handle := entry.token.Handle()
	abort := entry.abort
	s.queryMu.Unlock()
	defer captured.release()
	native := false
	if handle != nil {
		e = captured.driver.Cancel(ctx, captured.config, *handle)
		if ctx.Err() != nil {
			return CancelOutcome{}, ctx.Err()
		}
		if e == nil {
			native = true
		} else if abort == nil {
			return CancelOutcome{}, e
		}
	}
	if abort == nil {
		if native {
			return CancelOutcome{CancelCancelled}, nil
		}
		return CancelOutcome{CancelNotStoppable}, nil
	}
	if native {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-entry.done:
			return CancelOutcome{CancelCancelled}, nil
		case <-ctx.Done():
			return CancelOutcome{}, ctx.Err()
		case <-timer.C:
		}
	}
	s.queryMu.Lock()
	select {
	case <-entry.done:
		s.queryMu.Unlock()
		if native {
			return CancelOutcome{CancelCancelled}, nil
		}
		return CancelOutcome{CancelNotRunning}, nil
	default:
	}
	entry.aborted = true
	s.queryMu.Unlock()
	abort()
	return CancelOutcome{CancelAborted}, nil
}

// CloseForUser preserves shared governed tunnel/connection generations. The
// route's workspace/feature gate remains separate from this discover check.
func (s *Service) CloseForUser(ctx context.Context, connection, user string) error {
	if e := s.Authorize(ctx, connection, user, nil, "discover"); e != nil {
		return e
	}
	policy, e := s.access.policy(ctx, connection)
	if e != nil {
		return e
	}
	if policy.Mode != access.Enforced {
		return s.CloseConnection(ctx, connection)
	}
	prefix := connection + "\x00" + user + "\x00"
	entries := []activeDriver{}
	s.lifecycles.mu.Lock()
	for owner, entry := range s.active {
		if strings.HasPrefix(owner, prefix) {
			entries = append(entries, entry)
			delete(s.active, owner)
		}
	}
	s.lifecycles.mu.Unlock()
	for _, entry := range entries {
		entry.driver.Close(ctx, entry.key)
	}
	return nil
}
