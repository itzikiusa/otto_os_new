package daemon

import (
	"context"
	"otto/internal/channels"
	"strings"
	"testing"
)

func TestWorkflowHostOwnsActualChannelTriggerAndClosesIt(t *testing.T) {
	f, r := workflowHostFixture(t)
	if r.channelTrigger == nil {
		t.Fatal("actual workflow trigger owner absent")
	}
	q := channels.ChannelTriggerInput{WorkspaceID: f.session.WorkspaceID, Channel: "slack", Chat: "private", User: "external", Text: "help"}
	got := r.channelTrigger.TryControl(context.Background(), q)
	if got == nil || !strings.Contains(got.Reply, "Otto workflow commands") {
		t.Fatal(got)
	}
	if f.manager.LiveCount() != 0 {
		t.Fatal("trigger constructor started a provider")
	}
	r.Close()
	if got = r.channelTrigger.TryControl(context.Background(), q); got != nil {
		t.Fatal("closed workflow child admitted", got)
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed state closed", e)
	}
}
