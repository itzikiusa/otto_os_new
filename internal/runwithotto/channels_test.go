package runwithotto

import (
	"context"
	"otto/internal/channels"
	"strings"
	"testing"
)

func TestSourceChannelApprovalDecisionParsing(t *testing.T) {
	for _, q := range []struct{ in, want string }{{"approve", "approve"}, {"Approved.", ""}, {"approved", "approve"}, {"reject!", "reject"}, {"/run reject", "reject"}, {"ship it", ""}} {
		if got := channelDecision(q.in); got != q.want {
			t.Fatal(q, got)
		}
	}
}
func TestSourceChannelRunArgumentExtraction(t *testing.T) {
	for _, q := range []struct {
		in, want string
		ok       bool
	}{{"/run PROJ-1", "PROJ-1", true}, {"/run", "", true}, {"hey, run with otto: fix the login bug", "fix the login bug", true}, {"just chatting", "", false}, {"/runbook for deploys", "", false}, {"/running late", "", false}, {"should we run with otto or not?", "", false}, {"Run with Otto fix the build", "fix the build", true}} {
		v, ok := channelRunArg(q.in)
		if v != q.want || ok != q.ok {
			t.Fatal(q, v, ok)
		}
	}
}
func TestSourceChannelTriggerUsesActualThreadApprovalAndChatUser(t *testing.T) {
	r, run, _ := controlFixture(t)
	ctx := context.Background()
	chat, thread := "chat", "thread"
	if e := r.o.Service.repo.SetFields(ctx, run.ID, Patch{}); e != nil {
		t.Fatal(e)
	}
	if _, e := r.o.Service.o.Store.Writer.Exec(`UPDATE otto_runs SET origin_chat=?,origin_thread=?,status='awaiting_approval' WHERE id=?`, chat, thread, run.ID); e != nil {
		t.Fatal(e)
	}
	trigger, e := NewChannelRunTrigger(r, "root")
	if e != nil {
		t.Fatal(e)
	}
	in := channels.ChannelTriggerInput{WorkspaceID: "ws", Channel: "slack", Chat: chat, Thread: &thread, User: "chat-actor", Text: "REJECT!"}
	wrong := "elsewhere"
	in.Thread = &wrong
	if got := trigger.Handle(ctx, in); got != nil {
		t.Fatal("matched other thread", got)
	}
	in.Thread = &thread
	got := trigger.Handle(ctx, in)
	if got == nil || got.Reply != "🛑 *Control fixture* — rejected." {
		t.Fatal(got)
	}
	fresh, e := r.o.Service.repo.Get(ctx, run.ID)
	if e != nil || fresh.ApprovedBy == nil || *fresh.ApprovedBy != "chat-actor" {
		t.Fatal(fresh, e)
	}
	if got := trigger.Handle(ctx, in); got != nil {
		t.Fatal("consumed stale approval", got)
	}
	in.Text = "/run"
	if got := trigger.Handle(ctx, in); got == nil || !strings.HasPrefix(got.Reply, "Usage: `/run <Jira key") {
		t.Fatal(got)
	}
	in.Text = "just chatting"
	if got := trigger.Handle(ctx, in); got != nil {
		t.Fatal(got)
	}
}
