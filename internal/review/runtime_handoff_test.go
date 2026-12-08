//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"errors"
	"otto/internal/auth"
	"otto/internal/sessioninput"
	"strings"
	"testing"
	"time"
)

func TestSourceHandoffSelectsCommentsAndRendersWithoutPolicyChanges(t *testing.T) {
	p := "a.go"
	line := uint32(4)
	comments := []Comment{{ID: "one", Path: &p, Line: &line, Severity: CommentBug, Body: "first", State: CommentDraft}, {ID: "two", Severity: CommentWarn, Body: "second", State: CommentDeclined}}
	got, e := HandoffPrompt(comments, nil)
	must(t, e)
	want := "A code review of the changes in this repository found the following issues. Please review each and fix the ones that are valid, then summarize what you changed:\n\n- a.go:4 [bug] first\n"
	if got != want {
		t.Fatalf("%q", got)
	}
	ids := []string{"two", "two"}
	got, e = HandoffPrompt(comments, &ids)
	must(t, e)
	if !strings.HasSuffix(got, "- (general) [warn] second\n") {
		t.Fatal(got)
	}
	empty := []string{}
	if _, e = HandoffPrompt(comments, &empty); e == nil || !strings.Contains(e.Error(), "no findings to hand off") {
		t.Fatal(e)
	}
}
func TestSharedDelayedSessionInputJoinsCancellationAndReauthenticates(t *testing.T) {
	r, _, _ := newReviewRuntimeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := sessioninput.DelayInput(ctx, r.o.Reviews.store, r.o.Manager, "root", "missing", "invalid", "prompt", time.Hour); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e := sessioninput.DelayInput(context.Background(), r.o.Reviews.store, r.o.Manager, "root", "missing", "invalid", "prompt", 0); e == nil {
		t.Fatal("invalid bearer reached input")
	}
	users, e := r.o.Users.List(context.Background())
	must(t, e)
	token, _, e := auth.New(r.o.Reviews.store).IssueAPIToken(context.Background(), users[0].ID, nil)
	must(t, e)
	if e := sessioninput.DelayInput(context.Background(), r.o.Reviews.store, r.o.Manager, "different", "missing", token, "prompt", 0); e == nil {
		t.Fatal("different credential actor reached manager")
	}
	if r.o.Manager.LiveCount() != 0 {
		t.Fatal("delayed input created a session")
	}
}
func TestRuntimeHandoffRefusesNoCommentsBeforeAnyAgent(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	users, e := r.o.Users.List(context.Background())
	must(t, e)
	_, e = r.Handoff(context.Background(), users[0], q.ReviewID, HandoffRequest{Provider: "fixture"}, "unused")
	if e == nil || !strings.Contains(e.Error(), "no findings to hand off") {
		t.Fatal(e)
	}
	if r.o.Manager.LiveCount() != 0 {
		t.Fatal("empty handoff spawned agent")
	}
}
