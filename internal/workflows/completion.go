package workflows

import (
	"otto/internal/state"
	"sync"
)

// Completion hints are scoped to the selected store and exact run. They are
// passive leases owned by the waiting call, never a background observer. A hint
// only requests a fresh durable read; SQLite remains completion authority.
type completionKey struct {
	db *state.Store
	id string
}

var completionHub = struct {
	sync.Mutex
	receivers map[completionKey]map[chan struct{}]struct{}
}{receivers: map[completionKey]map[chan struct{}]struct{}{}}

// SubscribeRunCompletion must precede the caller's durable status read so a
// commit between that read and its wait cannot be missed. The caller must
// release its lease on every path. Notifications are one-shot and best-effort;
// writers outside these Store helpers still require the caller's fallback.
func (s *Store) SubscribeRunCompletion(id string) (<-chan struct{}, func()) {
	if s == nil || s.db == nil {
		return nil, func() {}
	}
	key := completionKey{s.db, id}
	ch := make(chan struct{})
	completionHub.Lock()
	if completionHub.receivers[key] == nil {
		completionHub.receivers[key] = map[chan struct{}]struct{}{}
	}
	completionHub.receivers[key][ch] = struct{}{}
	completionHub.Unlock()
	return ch, func() {
		completionHub.Lock()
		defer completionHub.Unlock()
		receivers := completionHub.receivers[key]
		delete(receivers, ch)
		if len(receivers) == 0 {
			delete(completionHub.receivers, key)
		}
	}
}
func announceCompletion(db *state.Store, id string) {
	completionHub.Lock()
	defer completionHub.Unlock()
	key := completionKey{db, id}
	receivers := completionHub.receivers[key]
	delete(completionHub.receivers, key)
	for ch := range receivers {
		close(ch)
	}
}
