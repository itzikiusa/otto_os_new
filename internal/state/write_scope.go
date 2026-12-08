package state

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
)

var errWriteScopeExpired = errors.New("write admission scope has expired")
var errWriteScopeNested = errors.New("write admission scopes cannot be nested")

type writeScopeContextKey struct{}
type writeScope struct {
	store  *Store
	mu     sync.Mutex
	active atomic.Bool
}

func writeScopeFor(ctx context.Context, store *Store) *writeScope {
	scope, _ := ctx.Value(writeScopeContextKey{}).(*writeScope)
	if scope != nil && scope.store == store {
		return scope
	}
	return nil
}
func (scope *writeScope) transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if !scope.active.Load() {
		return errWriteScopeExpired
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	return scope.store.writeTransaction(ctx, fn)
}

// WithWriteScope reserves this Store's canonical writer admission before a
// caller takes a short generation fence. The callback is synchronous: scoped
// contexts must not escape to goroutines or retained callbacks. Existing
// WithWrite calls inside it retain independent rollback/commit semantics and
// serialize on the same admission; this is not a transaction or a SQL handle.
// A stale context is rejected after return (including panic), never accepted as
// authority to write under a later owner's admission. Another Store still
// requires its own admission. Nested scopes are rejected rather than blocked.
func (s *Store) WithWriteScope(ctx context.Context, fn func(context.Context) error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if prior := writeScopeFor(ctx, s); prior != nil {
		if !prior.active.Load() {
			return errWriteScopeExpired
		}
		return errWriteScopeNested
	}
	select {
	case s.writeAdmission <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	scope := &writeScope{store: s}
	scope.active.Store(true)
	defer func() { scope.mu.Lock(); scope.active.Store(false); scope.mu.Unlock(); <-s.writeAdmission }()
	if e := ctx.Err(); e != nil {
		return e
	}
	return fn(context.WithValue(ctx, writeScopeContextKey{}, scope))
}
