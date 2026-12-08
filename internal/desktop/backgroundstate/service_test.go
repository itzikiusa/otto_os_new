package backgroundstate

import (
	"context"
	"otto/internal/desktop/bridge"
	"sync"
	"testing"
	"time"
)

// Only the platform edge is fake: production Service owns admission, snapshot
// ordering, bounded publication, captured generations and teardown joins.
type fakeSource struct {
	mu           sync.Mutex
	initial      bridge.WindowBackgroundState
	callbacks    []func(bridge.WindowBackgroundState)
	active, peak int
}

func (s *fakeSource) Watch(callback func(bridge.WindowBackgroundState)) (bridge.WindowBackgroundState, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active++
	if s.active > s.peak {
		s.peak = s.active
	}
	s.callbacks = append(s.callbacks, callback)
	var once sync.Once
	return s.initial, func() { once.Do(func() { s.mu.Lock(); s.active--; s.mu.Unlock() }) }, nil
}
func (s *fakeSource) callback(index int) func(bridge.WindowBackgroundState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.callbacks[index]
}

type delivery struct {
	target   bridge.EventTarget
	snapshot bridge.WindowBackgroundState
}

func next(t *testing.T, events <-chan delivery) delivery {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(time.Second):
		t.Fatal("missing bounded background delivery")
		return delivery{}
	}
}
func quiet(t *testing.T, events <-chan delivery) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unexpected background delivery: %#v", event)
	case <-time.After(25 * time.Millisecond):
	}
}

func TestAtomicInitialSnapshotAndChangesUseCapturedTarget(t *testing.T) {
	source := &fakeSource{initial: bridge.WindowBackgroundState{Visible: true, Revision: 1}}
	events := make(chan delivery, 8)
	service := New(source, func(_ context.Context, target bridge.EventTarget, state bridge.WindowBackgroundState) error {
		events <- delivery{target, state}
		return nil
	})
	defer service.Close(context.Background())
	target := bridge.EventTarget{ViewID: 1, Generation: 2}
	if err := service.Bind(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	initial := next(t, events)
	if initial.target != target || initial.snapshot != source.initial {
		t.Fatalf("initial snapshot lost: %#v", initial)
	}
	state := bridge.WindowBackgroundState{Visible: false, Occluded: true, BatteryConserve: true, Revision: 2}
	source.callback(0)(state)
	changed := next(t, events)
	if changed.target != target || changed.snapshot != state {
		t.Fatalf("native snapshot changed: %#v", changed)
	}
}

func TestOldCallbacksCannotReachReplacementGenerationAndThereIsOneWatch(t *testing.T) {
	source := &fakeSource{initial: bridge.WindowBackgroundState{Visible: true, Revision: 1}}
	events := make(chan delivery, 16)
	service := New(source, func(_ context.Context, target bridge.EventTarget, state bridge.WindowBackgroundState) error {
		events <- delivery{target, state}
		return nil
	})
	defer service.Close(context.Background())
	first := bridge.EventTarget{ViewID: 1, Generation: 1}
	replacement := bridge.EventTarget{ViewID: 1, Generation: 2}
	if err := service.Bind(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	next(t, events)
	stale := source.callback(0)
	if err := service.Bind(context.Background(), replacement); err != nil {
		t.Fatal(err)
	}
	if event := next(t, events); event.target != replacement {
		t.Fatal("replacement initial snapshot lost")
	}
	stale(bridge.WindowBackgroundState{Visible: false, Revision: 100})
	quiet(t, events)
	source.callback(1)(bridge.WindowBackgroundState{Visible: true, Occluded: true, Revision: 2})
	if event := next(t, events); event.target != replacement || event.snapshot.Revision != 2 {
		t.Fatalf("replacement callback misdirected: %#v", event)
	}
	source.mu.Lock()
	active, peak := source.active, source.peak
	source.mu.Unlock()
	if active != 1 || peak != 1 {
		t.Fatalf("native observers duplicated: active%d peak%d", active, peak)
	}
}

func TestDuplicateAndOutOfOrderNativeRevisionsAreIgnored(t *testing.T) {
	source := &fakeSource{initial: bridge.WindowBackgroundState{Visible: true, Revision: 10}}
	events := make(chan delivery, 8)
	service := New(source, func(_ context.Context, target bridge.EventTarget, state bridge.WindowBackgroundState) error {
		events <- delivery{target, state}
		return nil
	})
	defer service.Close(context.Background())
	if err := service.Bind(context.Background(), bridge.EventTarget{ViewID: 1, Generation: 1}); err != nil {
		t.Fatal(err)
	}
	next(t, events)
	for _, revision := range []uint64{10, 9, 1} {
		source.callback(0)(bridge.WindowBackgroundState{Occluded: true, Revision: revision})
	}
	quiet(t, events)
	source.callback(0)(bridge.WindowBackgroundState{Occluded: true, Revision: 11})
	if next(t, events).snapshot.Revision != 11 {
		t.Fatal("new revision lost")
	}
}

func TestPendingNativePublicationIsCoalescedToLatestSnapshot(t *testing.T) {
	source := &fakeSource{initial: bridge.WindowBackgroundState{Visible: true, Revision: 1}}
	started := make(chan struct{})
	release := make(chan struct{})
	events := make(chan delivery, 8)
	var once sync.Once
	var releaseOnce sync.Once
	releaseWork := func() { releaseOnce.Do(func() { close(release) }) }
	service := New(source, func(_ context.Context, target bridge.EventTarget, state bridge.WindowBackgroundState) error {
		once.Do(func() { close(started); <-release })
		events <- delivery{target, state}
		return nil
	})
	t.Cleanup(func() { releaseWork(); _ = service.Close(context.Background()) })
	if err := service.Bind(context.Background(), bridge.EventTarget{ViewID: 1, Generation: 1}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("publisher did not start")
	}
	for revision := uint64(2); revision <= 10001; revision++ {
		source.callback(0)(bridge.WindowBackgroundState{Occluded: true, Revision: revision})
	}
	releaseWork()
	if next(t, events).snapshot.Revision != 1 {
		t.Fatal("in-flight snapshot changed")
	}
	if event := next(t, events); event.snapshot.Revision != 10001 {
		t.Fatalf("unbounded/intermediate publication: %#v", event)
	}
	quiet(t, events)
}

func TestCloseRevokesCallbacksAndJoinsAcceptedDelivery(t *testing.T) {
	source := &fakeSource{initial: bridge.WindowBackgroundState{Visible: true, Revision: 1}}
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan error, 1)
	var releaseOnce sync.Once
	releaseWork := func() { releaseOnce.Do(func() { close(release) }) }
	service := New(source, func(ctx context.Context, _ bridge.EventTarget, _ bridge.WindowBackgroundState) error {
		close(started)
		<-release
		return ctx.Err()
	})
	t.Cleanup(func() { releaseWork(); _ = service.Close(context.Background()) })
	if err := service.Bind(context.Background(), bridge.EventTarget{ViewID: 1, Generation: 1}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("publisher did not start")
	}
	go func() { finished <- service.Close(context.Background()) }()
	select {
	case err := <-finished:
		t.Fatalf("close returned before native delivery joined: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	// An in-flight callback may outlive removal; admission must already be closed.
	source.callback(0)(bridge.WindowBackgroundState{Visible: true, Revision: 2})
	releaseWork()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("close never joined")
	}
	source.mu.Lock()
	active := source.active
	source.mu.Unlock()
	if active != 0 {
		t.Fatalf("observer retained after close: %d", active)
	}
	if err := service.Bind(context.Background(), bridge.EventTarget{ViewID: 1, Generation: 2}); err == nil {
		t.Fatal("closed publisher reopened")
	}
	if err := service.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
