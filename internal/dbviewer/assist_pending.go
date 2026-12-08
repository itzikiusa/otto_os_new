package dbviewer

import (
	"context"
	"errors"
	"sort"
	"sync"

	"otto/internal/core"
	"otto/internal/sessionmanager"
)

// Pending owners are deliberately separate from entries: possession of an
// in-progress assist ID never grants the private q-script query key.
type assistTurnOwner struct {
	cancel              context.CancelFunc
	owner               *assistPendingOwner
	attempted, captured bool
}
type assistPendingOwner struct {
	entry           assistEntry
	turns           map[*assistTurnOwner]struct{}
	retirements     map[*sessionmanager.SessionRetirement]struct{}
	closing         bool
	unprovedStartup bool
	latest          map[string]*sessionmanager.SessionRetirement
	done            chan struct{}
	doneOnce        sync.Once
}

func newAssistPendingOwner(entry assistEntry) *assistPendingOwner {
	return &assistPendingOwner{entry: entry, turns: map[*assistTurnOwner]struct{}{}, retirements: map[*sessionmanager.SessionRetirement]struct{}{}, done: make(chan struct{}), latest: map[string]*sessionmanager.SessionRetirement{}}
}
func (r *AssistRegistry) beginAssistTurn(id string, entry assistEntry, resumed bool, cancel context.CancelFunc) (*assistTurnOwner, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = map[string]*assistPendingOwner{}
	}
	owner := r.pending[id]
	if owner != nil && (owner.closing || owner.entry.userID != entry.userID || owner.entry.connectionID != entry.connectionID || owner.entry.workspaceID != entry.workspaceID) {
		return nil, core.Error{Kind: core.Conflict, Detail: "DB assistant is closing"}
	}
	if resumed {
		if _, ok := r.entries[id]; !ok {
			return nil, core.Error{Kind: core.NotFound, Detail: "DB assistant"}
		}
	}
	if owner == nil {
		owner = newAssistPendingOwner(entry)
		r.pending[id] = owner
	}
	turn := &assistTurnOwner{cancel: cancel, owner: owner}
	owner.turns[turn] = struct{}{}
	return turn, nil
}
func (r *AssistRegistry) attemptAssistStartup(turn *assistTurnOwner) {
	r.mu.Lock()
	turn.attempted = true
	r.mu.Unlock()
}
func (r *AssistRegistry) captureAssistRetirement(turn *assistTurnOwner, capability *sessionmanager.SessionRetirement) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if capability == nil {
		return
	}
	turn.captured = true // Account THIS turn before same-process deduplication.
	if id := capability.SessionID(); id != "" {
		turn.owner.latest[id] = capability
	}
	for retained := range turn.owner.retirements {
		if retained == capability || retained.SameProcess(capability) {
			return
		}
	}
	turn.owner.retirements[capability] = struct{}{}
}
func (r *AssistRegistry) readyAssistTurn(turn *assistTurnOwner, sid string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	turn.owner.entry.sessionID = sid
	return !turn.owner.closing
}
func (r *AssistRegistry) publishAssistTurn(id string, turn *assistTurnOwner, entry assistEntry) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending[id] != turn.owner || turn.owner.closing {
		return false
	}
	r.entries[id] = entry
	turn.owner.entry = entry
	return true
}
func (r *AssistRegistry) finishAssistTurn(id string, turn *assistTurnOwner) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if turn.attempted && !turn.captured {
		turn.owner.unprovedStartup = true
	}
	delete(turn.owner.turns, turn)
	if turn.owner.closing && len(turn.owner.turns) == 0 {
		turn.owner.doneOnce.Do(func() { close(turn.owner.done) })
	}
	if !turn.owner.closing && !turn.owner.unprovedStartup && len(turn.owner.turns) == 0 && len(turn.owner.retirements) > 0 {
		if _, published := r.entries[id]; !published {
			joined := true
			for cap := range turn.owner.retirements {
				if !cap.Joined() {
					joined = false
				}
			}
			if joined && r.pending[id] == turn.owner {
				delete(r.pending, id)
			}
		}
	}
}

// Authorization is the existing bound owner + workspace Editor rule. Never run
// arbitrary SQL/caller code while holding the registry lock.
func (r *AssistRegistry) closeAssistOwner(connection, id, user string, authorize func(assistEntry) error) (*assistPendingOwner, error) {
	r.mu.Lock()
	if r.pending == nil {
		r.pending = map[string]*assistPendingOwner{}
	}
	owner := r.pending[id]
	if owner == nil {
		if entry, ok := r.entries[id]; ok {
			owner = newAssistPendingOwner(entry)
			r.pending[id] = owner
		}
	}
	if owner == nil || owner.entry.connectionID != connection || owner.entry.userID != user {
		r.mu.Unlock()
		return nil, core.Error{Kind: core.NotFound, Detail: "db assist " + id}
	}
	entry := owner.entry
	r.mu.Unlock()
	if err := authorize(entry); err != nil {
		return nil, err
	}
	r.mu.Lock()
	if r.pending[id] != owner {
		r.mu.Unlock()
		return nil, core.Error{Kind: core.NotFound, Detail: "db assist " + id}
	}
	owner.closing = true
	cancels := make([]context.CancelFunc, 0, len(owner.turns))
	for turn := range owner.turns {
		cancels = append(cancels, turn.cancel)
	}
	delete(r.entries, id)
	if len(owner.turns) == 0 {
		owner.doneOnce.Do(func() { close(owner.done) })
	}
	r.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	return owner, nil
}
func (owner *assistPendingOwner) join(ctx context.Context) error {
	select {
	case <-owner.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	// done is closed under the registry lock only after all original workers have
	// finished; there can be no later capability insertion after this point.
	var proof error
	if owner.unprovedStartup {
		proof = core.Error{Kind: core.Conflict, Detail: "original attempted startup retirement is unproved"}
	}
	if owner.entry.sessionID != "" && len(owner.retirements) == 0 {
		proof = errors.Join(proof, core.Error{Kind: core.Conflict, Detail: "original assistant retirement capability unavailable"})
	}
	// An unproved startup must not prevent safe retirement of known originals.
	// It remains an error even after every known capability has joined.
	for capability := range owner.retirements {
		proof = errors.Join(proof, capability.Retire(ctx))
	}
	return proof
}

// All original workers have joined before this map is read. Only the latest
// actually CAPTURED generation of each owned session may change its status.
func (owner *assistPendingOwner) retireSessions(ctx context.Context, manager *sessionmanager.Manager) ([]*sessionmanager.OwnedRetirementLease, error) {
	ids := make([]string, 0, len(owner.latest))
	for id := range owner.latest {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	leases := make([]*sessionmanager.OwnedRetirementLease, 0, len(ids))
	release := func() {
		for _, lease := range leases {
			lease.Release()
		}
	}
	for _, id := range ids {
		lease, err := manager.AcquireOwnedRetirement(ctx, owner.latest[id])
		if err != nil {
			release()
			return nil, err
		}
		leases = append(leases, lease)
		if err = lease.Retire(ctx, false); err != nil {
			release()
			return nil, err
		}
	}
	return leases, nil
}
