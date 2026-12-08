package dbviewer

import (
	"encoding/json"
	"sync"
	"time"
	"weak"

	"otto/internal/dbdrivers/model"
)

const finishedTTL = 10 * time.Minute
const finishedMax = 50
const finishedMaxBytes uint64 = 128 * 1024 * 1024
const finishedSweepEvery = time.Minute

// Error is the source Error's rendered string, retained only after a detached
// waiter has gone. Live callers still receive the original typed error.
type queryOutcome struct {
	result  model.QueryResult
	failure *string
}
type finishedQuery struct {
	connection string
	outcome    queryOutcome
	at         time.Time
	bytes      uint64
}
type finishedStore struct {
	mu      sync.Mutex
	entries map[string]finishedQuery
	total   uint64
	janitor bool
}

func newFinishedStore() *finishedStore { return &finishedStore{entries: map[string]finishedQuery{}} }
func resultBytes(result model.QueryResult) uint64 {
	size := uint64(256 + len(result.Columns)*64)
	for _, row := range result.Rows {
		size += 16
		for _, cell := range row {
			size += model.ApproxJSONLen(cell)
		}
	}
	for _, more := range result.MoreResults {
		size += resultBytes(more)
	}
	return size
}
func outcomeBytes(out queryOutcome) uint64 {
	if out.failure != nil {
		return uint64(64 + len(*out.failure))
	}
	return resultBytes(out.result)
}
func (s *finishedStore) pruneLocked(now time.Time) {
	for key, entry := range s.entries {
		if now.Sub(entry.at) >= finishedTTL {
			s.total -= entry.bytes
			delete(s.entries, key)
		}
	}
	if len(s.entries) == 0 {
		s.entries = map[string]finishedQuery{}
	}
}
func (s *finishedStore) park(query, connection string, out queryOutcome, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	bytes := outcomeBytes(out)
	if old, exists := s.entries[query]; exists {
		s.total -= old.bytes
		delete(s.entries, query)
	}
	for len(s.entries) > 0 && (len(s.entries) >= finishedMax || s.total+bytes > finishedMaxBytes) {
		var key string
		var oldest time.Time
		first := true
		for id, value := range s.entries {
			if first || value.at.Before(oldest) {
				key = id
				oldest = value.at
				first = false
			}
		}
		s.total -= s.entries[key].bytes
		delete(s.entries, key)
	}
	// Like source, retain the newest outcome even if it alone exceeds the budget.
	s.entries[query] = finishedQuery{connection: connection, outcome: out, at: now, bytes: bytes}
	s.total += bytes
}
func (s *finishedStore) get(query, connection string, now time.Time) *finishedQuery {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	entry, ok := s.entries[query]
	if !ok || entry.connection != connection {
		return nil
	}
	entry.outcome.result = cloneResult(entry.outcome.result)
	entry.outcome.failure = clonePointer(entry.outcome.failure)
	return &entry
}
func (s *finishedStore) ensureJanitor() {
	s.mu.Lock()
	if s.janitor {
		s.mu.Unlock()
		return
	}
	s.janitor = true
	s.mu.Unlock()
	reference := weak.Make(s)
	go func() {
		ticker := time.NewTicker(finishedSweepEvery)
		defer ticker.Stop()
		for now := range ticker.C {
			store := reference.Value()
			if store == nil {
				return
			}
			store.mu.Lock()
			store.pruneLocked(now)
			store.mu.Unlock()
			store = nil
		}
	}()
}
func clonePointer[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func cloneCell(value any) any {
	switch v := value.(type) {
	case []any:
		out := make([]any, len(v))
		for i, cell := range v {
			out[i] = cloneCell(cell)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, cell := range v {
			out[k] = cloneCell(cell)
		}
		return out
	case json.RawMessage:
		return append(json.RawMessage(nil), v...)
	case []byte:
		return append([]byte(nil), v...)
	default:
		return value
	}
}
func cloneResult(result model.QueryResult) model.QueryResult {
	out := result
	out.Columns = append([]model.Column{}, result.Columns...)
	for i := range out.Columns {
		out.Columns[i].TypeHint = clonePointer(result.Columns[i].TypeHint)
	}
	out.Rows = make([][]any, len(result.Rows))
	for i, row := range result.Rows {
		out.Rows[i] = make([]any, len(row))
		for j, cell := range row {
			out.Rows[i][j] = cloneCell(cell)
		}
	}
	out.MoreResults = make([]model.QueryResult, len(result.MoreResults))
	for i, more := range result.MoreResults {
		out.MoreResults[i] = cloneResult(more)
	}
	out.RowsAffected = clonePointer(result.RowsAffected)
	out.Stats.BytesRead = clonePointer(result.Stats.BytesRead)
	out.Message = clonePointer(result.Message)
	out.TruncatedReason = clonePointer(result.TruncatedReason)
	out.Statement = clonePointer(result.Statement)
	out.AutoLimited = clonePointer(result.AutoLimited)
	if result.NextCursor != nil {
		v := cloneCell(*result.NextCursor)
		out.NextCursor = &v
	}
	return out
}
