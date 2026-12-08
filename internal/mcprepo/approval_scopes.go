package mcprepo

import (
	"errors"
	"sync"
	"weak"

	"otto/internal/mcp"
	"otto/internal/state"
)

type approvalHookScope struct {
	mu     sync.Mutex
	active bool
	hook   func(mcp.ApprovalChange)
	calls  sync.WaitGroup
}

var approvalScopes = struct {
	sync.Mutex
	entries map[weak.Pointer[state.Store]]*approvalHookScope
}{entries: map[weak.Pointer[state.Store]]*approvalHookScope{}}

// RegisterApprovalChangeScope is the host-lifetime adaptation for independently
// owned app stores in one process. It does not reset/replace source FIRST_WINS.
// One active owner may bind a Store. Revoke fences and joins callbacks before
// the owner's bus closes; call revoke outside its own callback. A weak inactive
// tombstone prevents fallback to a stale global hook without retaining Store or
// callback owners. Unscoped stores retain the original first-installed hook.
func RegisterApprovalChangeScope(store *state.Store, hook func(mcp.ApprovalChange)) (func(), error) {
	if store == nil || hook == nil {
		return nil, errors.New("approval scope requires actual store and event callback")
	}
	key := weak.Make(store)
	approvalScopes.Lock()
	for prior, entry := range approvalScopes.entries {
		if prior.Value() == nil {
			entry.mu.Lock()
			inactive := !entry.active
			entry.mu.Unlock()
			if inactive {
				delete(approvalScopes.entries, prior)
			}
		}
	}
	if previous := approvalScopes.entries[key]; previous != nil {
		previous.mu.Lock()
		active := previous.active
		previous.mu.Unlock()
		if active {
			approvalScopes.Unlock()
			return nil, errors.New("approval scope already has an active owner")
		}
	}
	scope := &approvalHookScope{active: true, hook: hook}
	approvalScopes.entries[key] = scope
	approvalScopes.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() { scope.mu.Lock(); scope.active = false; scope.hook = nil; scope.mu.Unlock(); scope.calls.Wait() })
	}, nil
}
func dispatchScopedApprovalChange(store *state.Store, change mcp.ApprovalChange) bool {
	approvalScopes.Lock()
	scope := approvalScopes.entries[weak.Make(store)]
	approvalScopes.Unlock()
	if scope == nil {
		return false
	}
	scope.mu.Lock()
	if !scope.active {
		scope.mu.Unlock()
		return true
	}
	hook := scope.hook
	scope.calls.Add(1)
	scope.mu.Unlock()
	defer scope.calls.Done()
	hook(change)
	return true
}
