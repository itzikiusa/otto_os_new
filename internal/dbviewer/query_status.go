package dbviewer

import (
	"context"
	"time"

	"otto/internal/access"
	"otto/internal/dbdrivers/model"
)

type QueryStatus struct {
	Status    string             `json:"status"`
	Result    *model.QueryResult `json:"result,omitempty"`
	Error     *string            `json:"error,omitempty"`
	ElapsedMS *uint64            `json:"elapsed_ms,omitempty"`
}

func (s *Service) Authorize(ctx context.Context, connection, user string, node *string, operation string) error {
	snap, e := s.accessSnapshot(ctx, connection)
	if e != nil {
		return e
	}
	return s.access.checkWith(ctx, snap.connection, snap.policy, user, accessChild(node), operation)
}
func (s *Service) QueryStatus(ctx context.Context, connection, user, query string) (QueryStatus, error) {
	if e := s.Authorize(ctx, connection, user, nil, "discover"); e != nil {
		return QueryStatus{}, e
	}
	policy, e := s.access.policy(ctx, connection)
	if e != nil {
		return QueryStatus{}, e
	}
	key := query
	if policy.Mode == access.Enforced {
		key = user + ":" + query
	}
	s.queryMu.Lock()
	entry := s.inFlight[key]
	if entry != nil && entry.connection == connection {
		elapsed := uint64(time.Since(entry.started).Milliseconds())
		s.queryMu.Unlock()
		return QueryStatus{Status: "running", ElapsedMS: &elapsed}, nil
	}
	s.queryMu.Unlock()
	if policy.Mode != access.Enforced {
		if old := s.finished.get(query, connection, time.Now()); old != nil {
			status := QueryStatus{Status: "done", Error: old.outcome.failure}
			if old.outcome.failure == nil {
				status.Result = &old.outcome.result
			}
			return status, nil
		}
	}
	return QueryStatus{Status: "unknown"}, nil
}
