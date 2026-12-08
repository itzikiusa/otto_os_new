package sessionmanager

import (
	"fmt"
	"testing"
	"time"
)

// Source live/attachment/watch map lookups borrow existing entries; rendering
// persisted history must not allocate permanent runtime state for offline IDs.
func TestOfflineReadFacadesDoNotRetainRuntimeSlots(t *testing.T) {
	m, _, _, _ := fixture(t)
	m.mu.Lock()
	before := len(m.sessions)
	m.mu.Unlock()
	for i := 0; i < 1000; i++ {
		id := fmt.Sprintf("offline-history-%d", i)
		if m.LiveHandle(id) != nil || m.IsLive(id) || m.AttachedCount(id) != 0 || m.IsAttached(id) {
			t.Fatalf("offline session %s reported live/attached", id)
		}
		if g := m.GridState(id); g.Cols != 0 || g.Rows != 0 || g.Owner != nil {
			t.Fatalf("offline grid: %#v", g)
		}
		if !m.MayResize(id, 42) || m.ViewedWithin(id, time.Hour) || m.IsWatched(id) || m.EngineTurnOpen(id) || m.IsPassiveResume(id) {
			t.Fatalf("offline watch/authority state for %s", id)
		}
	}
	m.mu.Lock()
	after := len(m.sessions)
	m.mu.Unlock()
	if after != before {
		t.Fatalf("read-only history grew retained runtime slots from %d to %d", before, after)
	}
}
