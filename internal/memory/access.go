package memory

import (
	"context"
	"database/sql"
	"encoding/json"

	"otto/internal/chronotime"
)

type accessUpdate struct {
	workspace string
	ids       []string
}

// Close cancels/joins only this service's best-effort access writer. The host
// first stops borrowers, then closes Memory, and finally its borrowed Store.
func (s *Service) Close() {
	if s.remote != nil {
		_ = s.remote.Close()
	}
	s.accessMu.Lock()
	s.accessClosed = true
	s.accessCancel()
	done := s.accessDone
	s.accessMu.Unlock()
	if done != nil {
		<-done
	}
}
func (s *Service) enqueueAccess(ws string, ids []string) {
	if len(ids) == 0 {
		return
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	if s.accessClosed {
		return
	}
	if s.accessDone == nil {
		s.accessDone = make(chan struct{})
		go s.accessWriter()
	}
	update := accessUpdate{ws, append([]string(nil), ids...)}
	// Source access accounting is non-critical and must not make Search wait on
	// the writer. Bound pending work as well as concurrency; overload is a failed
	// best-effort update, never a claim that it was persisted.
	select {
	case s.accessQueue <- update:
	default:
	}
}
func (s *Service) accessWriter() {
	defer close(s.accessDone)
	for {
		select {
		case <-s.accessContext.Done():
			return
		case update := <-s.accessQueue:
			_ = s.bumpAccess(s.accessContext, update.workspace, update.ids)
		}
	}
}
func (s *Service) bumpAccess(ctx context.Context, ws string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return dbError("memory.bump_access", err)
	}
	return s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE memories SET access_count=access_count+1,last_accessed_at=? WHERE workspace_id=? AND id IN(SELECT value FROM json_each(?))", chronotime.Now().RFC3339(), ws, string(encoded))
		if err != nil {
			return dbError("memory.bump_access", err)
		}
		return nil
	})
}
