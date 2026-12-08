package product

import (
	"context"
	"otto/internal/identity"
	"testing"
	"time"
)

func TestIndependentBlenderCloseCancelsAndJoinsBlockedJobAuthorityRead(t *testing.T) {
	s, _, _, _ := blenderFixture(t, &blenderMock{})
	ctx := context.Background()
	s.registry.upsert(RenderJob{ID: "private-job", AttachmentID: "a", WorkspaceID: "ws", Status: "done"})
	s.options.Store.Reader.SetMaxOpenConns(1)
	held, e := s.options.Store.Reader.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer held.Close()
	before := s.options.Store.Reader.Stats().WaitCount
	result := make(chan error, 1)
	go func() { _, err := s.Job(ctx, identity.User{ID: "owner"}, "private-job"); result <- err }()
	deadline := time.After(time.Second)
	for s.options.Store.Reader.Stats().WaitCount == before {
		select {
		case e := <-result:
			t.Fatal("job did not block in real authority read", e)
		case <-deadline:
			t.Fatal("job never queued on actual reader")
		case <-time.After(time.Millisecond):
		}
	}
	closeCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	e = s.Close(closeCtx)
	if e != nil {
		t.Errorf("service Close did not cancel/join its admitted authority read: %v", e)
	}
	select {
	case e = <-result:
		if e == nil {
			t.Error("blocked authority read completed successfully while pool held")
		}
	default:
		t.Error("admitted Job query outlived Close")
	}
	held.Close()
	if e = s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
}
