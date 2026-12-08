package projector

import (
	"context"
	"testing"

	"otto/internal/events"
)

func TestInitialBackfillCompletionDoesNotGateOrMuteLiveEvents(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus, err := events.NewBus(8)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	p := &SessionProjector{ctx: ctx, cancel: cancel, events: bus, initialDone: make(chan struct{})}
	entered, release := make(chan struct{}), make(chan struct{})
	seen := make(chan events.Event, 2)
	p.startWith(func(ctx context.Context) {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}, func(_ context.Context, event events.Event) { seen <- event })
	defer p.Close()
	<-entered
	select {
	case <-p.InitialBackfillDone():
		t.Fatal("unfinished initial worker reported completion")
	default:
	}
	if _, err = bus.Publish(events.Notice{Title: "during initial backfill"}); err != nil {
		t.Fatal(err)
	}
	if event := <-seen; event.(events.Notice).Title != "during initial backfill" {
		t.Fatal(event)
	}
	select {
	case <-p.InitialBackfillDone():
		t.Fatal("live event prematurely completed startup worker")
	default:
	}
	close(release)
	<-p.InitialBackfillDone()
	if _, err = bus.Publish(events.Notice{Title: "after initial backfill"}); err != nil {
		t.Fatal(err)
	}
	if event := <-seen; event.(events.Notice).Title != "after initial backfill" {
		t.Fatal(event)
	}
}

func TestInitialBackfillCompletionIncludesCancelledWorkerJoin(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus, err := events.NewBus(8)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	p := &SessionProjector{ctx: ctx, cancel: cancel, events: bus, initialDone: make(chan struct{})}
	entered, left := make(chan struct{}), make(chan struct{})
	p.startWith(func(ctx context.Context) { close(entered); <-ctx.Done(); close(left) }, func(context.Context, events.Event) {})
	defer p.Close()
	<-entered
	cancel()
	<-p.InitialBackfillDone()
	select {
	case <-left:
	default:
		t.Fatal("completion preceded cancelled startup worker return")
	}
	p.Close()
}
