package dbviewer

import (
	"context"
	"otto/internal/core"
	"otto/internal/sessionmanager"
	"testing"
)

func TestAssistAttemptWithoutCaptureCannotClaimJoinedClose(t *testing.T) {
	for _, older := range []bool{false, true} {
		r := &AssistRegistry{entries: map[string]assistEntry{}}
		e := assistEntry{connectionID: "c", workspaceID: "w", userID: "alice"}
		first, err := r.beginAssistTurn("id", e, false, func() {})
		if err != nil {
			t.Fatal(err)
		}
		if older {
			r.captureAssistRetirement(first, &sessionmanager.SessionRetirement{})
			if !r.publishAssistTurn("id", first, e) {
				t.Fatal("first publication failed")
			}
			r.finishAssistTurn("id", first)
			first, err = r.beginAssistTurn("id", e, true, func() {})
			if err != nil {
				t.Fatal(err)
			}
		}
		r.attemptAssistStartup(first)
		r.finishAssistTurn("id", first)
		owner, err := r.closeAssistOwner("c", "id", "alice", func(assistEntry) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		assertErrorKind(t, owner.join(context.Background()), core.Conflict, "startup retirement")
		if r.pending["id"] != owner {
			t.Fatal("unproved startup evidence removed")
		}
	}
}
func TestAssistCancellationBeforeWorkerStartupCanProveNoAttempt(t *testing.T) {
	r := &AssistRegistry{entries: map[string]assistEntry{}}
	e := assistEntry{connectionID: "c", workspaceID: "w", userID: "alice"}
	turn, err := r.beginAssistTurn("id", e, false, func() {})
	if err != nil {
		t.Fatal(err)
	}
	r.finishAssistTurn("id", turn)
	owner, err := r.closeAssistOwner("c", "id", "alice", func(assistEntry) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = owner.join(context.Background()); err != nil {
		t.Fatal("no-start turn falsely unproved", err)
	}
}
func TestEveryResumeCaptureIsAccountedEvenWhenOriginalCapabilityAlreadyRetained(t *testing.T) {
	r := &AssistRegistry{entries: map[string]assistEntry{}}
	e := assistEntry{connectionID: "c", workspaceID: "w", userID: "alice"}
	cap := &sessionmanager.SessionRetirement{}
	first, err := r.beginAssistTurn("id", e, false, func() {})
	if err != nil {
		t.Fatal(err)
	}
	r.attemptAssistStartup(first)
	r.captureAssistRetirement(first, cap)
	r.publishAssistTurn("id", first, e)
	r.finishAssistTurn("id", first)
	second, err := r.beginAssistTurn("id", e, true, func() {})
	if err != nil {
		t.Fatal(err)
	}
	r.attemptAssistStartup(second)
	r.captureAssistRetirement(second, cap)
	r.finishAssistTurn("id", second)
	if second.owner.unprovedStartup {
		t.Fatal("deduplicated original capture was lost")
	}
	if !second.captured {
		t.Fatal("this turn was not positively captured")
	}
}
