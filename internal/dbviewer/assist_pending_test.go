package dbviewer

import (
	"context"
	"otto/internal/core"
	"testing"
	"time"
)

func TestAssistPendingIsPrivateAndCloseFencesLatePublication(t *testing.T) {
	r := &AssistRegistry{entries: map[string]assistEntry{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entry := assistEntry{userID: "alice", workspaceID: "w", connectionID: "c", key: "private"}
	turn, err := r.beginAssistTurn("id", entry, false, cancel)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.lookup("id"); ok {
		t.Fatal("pending query key published")
	}
	owner, err := r.closeAssistOwner("c", "id", "alice", func(assistEntry) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil {
		t.Fatal("original cancel not called")
	}
	if r.publishAssistTurn("id", turn, entry) {
		t.Fatal("closed turn reinserted registry")
	}
	if _, err = r.beginAssistTurn("id", entry, false, func() {}); err == nil {
		t.Fatal("closing owner admitted replacement")
	}
	done := make(chan error, 1)
	go func() { done <- owner.join(context.Background()) }()
	select {
	case <-done:
		t.Fatal("close returned before original turn finished")
	default:
	}
	r.finishAssistTurn("id", turn)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("join did not finish")
	}
}

func TestAssistPendingCloseAuthorizationCannotCancelOtherOwner(t *testing.T) {
	r := &AssistRegistry{entries: map[string]assistEntry{}}
	canceled := false
	entry := assistEntry{userID: "alice", workspaceID: "w", connectionID: "c"}
	turn, err := r.beginAssistTurn("id", entry, false, func() { canceled = true })
	if err != nil {
		t.Fatal(err)
	}
	defer r.finishAssistTurn("id", turn)
	for _, pair := range [][2]string{{"other", "alice"}, {"c", "bob"}} {
		_, err = r.closeAssistOwner(pair[0], "id", pair[1], func(assistEntry) error { return nil })
		assertErrorKind(t, err, core.NotFound, "db assist")
	}
	denied := core.Error{Kind: core.Forbidden, Detail: "editor"}
	_, err = r.closeAssistOwner("c", "id", "alice", func(assistEntry) error { return denied })
	assertErrorKind(t, err, core.Forbidden, "editor")
	if canceled {
		t.Fatal("unauthorized close canceled owner")
	}
}

func TestAssistPendingJoinDeadlineRetainsOriginalOwner(t *testing.T) {
	r := &AssistRegistry{entries: map[string]assistEntry{}}
	entry := assistEntry{userID: "alice", workspaceID: "w", connectionID: "c"}
	turn, err := r.beginAssistTurn("id", entry, false, func() {})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := r.closeAssistOwner("c", "id", "alice", func(assistEntry) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err = owner.join(ctx); err == nil {
		t.Fatal("unjoined original accepted")
	}
	again, err := r.closeAssistOwner("c", "id", "alice", func(assistEntry) error { return nil })
	if err != nil || again != owner {
		t.Fatal("pending ownership lost", err)
	}
	r.finishAssistTurn("id", turn)
	if err = again.join(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAssistConcurrentTurnsShareCloseFenceAndKeyPublicationStaysLate(t *testing.T) {
	r := &AssistRegistry{entries: map[string]assistEntry{}}
	e := assistEntry{userID: "alice", workspaceID: "w", connectionID: "c", key: "key"}
	first, err := r.beginAssistTurn("id", e, false, func() {})
	if err != nil {
		t.Fatal(err)
	}
	if !r.publishAssistTurn("id", first, e) {
		t.Fatal("successful turn not published")
	}
	r.finishAssistTurn("id", first)
	second, err := r.beginAssistTurn("id", e, true, func() {})
	if err != nil {
		t.Fatal(err)
	}
	third, err := r.beginAssistTurn("id", e, true, func() {})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := r.closeAssistOwner("c", "id", "alice", func(assistEntry) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	r.finishAssistTurn("id", second)
	select {
	case <-owner.done:
		t.Fatal("joined before second original completed")
	default:
	}
	if r.publishAssistTurn("id", third, e) {
		t.Fatal("late resume resurrected entry")
	}
	r.finishAssistTurn("id", third)
	if err = owner.join(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAssistPublishedWithoutOriginalHandleCannotClaimRetirement(t *testing.T) {
	r := &AssistRegistry{entries: map[string]assistEntry{"id": {userID: "alice", workspaceID: "w", connectionID: "c", sessionID: "s"}}}
	owner, err := r.closeAssistOwner("c", "id", "alice", func(assistEntry) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	assertErrorKind(t, owner.join(context.Background()), core.Conflict, "capability unavailable")
}
