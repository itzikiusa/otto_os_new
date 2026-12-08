package daemon

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Root promotes this only after the concrete application.maintenance field is
// present. The private wait seam records the unchanged source durations and
// holds the original loop callback; no production cadence setting is added.
func TestApplicationMaintenanceCloseJoinsOriginalLoopsBeforeBorrowedOwners(t *testing.T) {
	f := integrated(t, nil)
	r := f.app.maintenance
	if r == nil {
		t.Fatal("application omitted real maintenance owner")
	}
	if r.store != f.store || r.auth == nil || !r.auth.UsesStore(f.store) || r.manager != f.app.sessions || r.workflows != f.app.workflows.store {
		t.Fatal("maintenance did not borrow application's actual selected owners")
	}
	entered := make(chan time.Duration, 2)
	cancelled := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(finish)
	r.wait = func(ctx context.Context, d time.Duration) bool {
		entered <- d
		<-ctx.Done()
		cancelled <- struct{}{}
		<-release
		return false
	}
	var earlyBorrowedClose atomic.Bool
	observe := func() {
		r.mu.Lock()
		closed := r.closed
		r.mu.Unlock()
		if !closed {
			earlyBorrowedClose.Store(true)
		}
	}
	originalStop := f.app.stopSessions
	f.app.stopSessions = func() { observe(); originalStop() }
	originalEvents := f.app.closeEvents
	f.app.closeEvents = func() { observe(); originalEvents() }
	if e := f.app.startBackground(context.Background()); e != nil {
		t.Fatal(e)
	}
	durations := map[time.Duration]bool{}
	for i := 0; i < 2; i++ {
		select {
		case d := <-entered:
			durations[d] = true
		case <-time.After(3 * time.Second):
			t.Fatal("actual immediate maintenance loops did not reach original waits")
		}
	}
	if len(durations) != 2 || !durations[time.Hour] || !durations[24*time.Hour] {
		t.Fatal("source cadences changed", durations)
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	for i := 0; i < 2; i++ {
		select {
		case <-cancelled:
		case <-time.After(3 * time.Second):
			t.Fatal("application close did not cancel both maintenance loops")
		}
	}
	select {
	case <-closed:
		t.Fatal("application teardown escaped original maintenance wait callbacks")
	case <-time.After(30 * time.Millisecond):
	}
	if earlyBorrowedClose.Load() {
		t.Fatal("borrowed Manager/Bus teardown preceded maintenance Close")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed Store unavailable while maintenance owns shutdown", e)
	}
	finish()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("application did not join after original maintenance callbacks released")
	}
	if earlyBorrowedClose.Load() {
		t.Fatal("borrowed Manager/Bus teardown preceded maintenance Close")
	}
	if e := r.Start(context.Background()); e == nil {
		t.Fatal("closed actual maintenance owner reactivated")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("application closed borrowed Store", e)
	}
}
