package channels

import (
	"context"
	"fmt"
	"testing"

	"otto/internal/channelmodel"
)

func TestConversationBindingFullKeyIsolationCancellationAndStaleDetach(t *testing.T) {
	b, _, _ := bridgeFixture(t)
	thread, empty := "10.000001", ""
	keys := []bridgeKey{
		bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C"}),
		bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &empty}),
		bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread}),
		bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "other", Chat: "C", Thread: &thread}),
		bridgeConversation(channelmodel.Telegram, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread}),
		bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "other", Thread: &thread}),
	}
	for n, k := range keys {
		if e := b.publishConversationBinding(context.Background(), k, fmt.Sprint("id-", n)); e != nil {
			t.Fatal(e)
		}
	}
	for n, k := range keys {
		got, e := b.conversationBinding(context.Background(), k)
		if e != nil || got == nil || got.SessionID != fmt.Sprint("id-", n) || got.Detached || !got.NeedsHistory {
			t.Fatal("key alias/initialization lost", n, got, e)
		}
	}
	if e := b.markConversationDetached(context.Background(), keys[0], "stale-generation", true); e != nil {
		t.Fatal(e)
	}
	got, e := b.conversationBinding(context.Background(), keys[0])
	if e != nil || got.Detached || got.SessionID != "id-0" {
		t.Fatal("stale detach replaced current authority", got, e)
	}
	if e = b.markConversationDetached(context.Background(), keys[0], "id-0", true); e != nil {
		t.Fatal(e)
	}
	got, e = b.conversationBinding(context.Background(), keys[1])
	if e != nil || got.Detached {
		t.Fatal("nil-thread detach changed explicit empty thread", got, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e = b.publishConversationBinding(ctx, keys[1], "cancelled"); e == nil {
		t.Fatal("cancelled publication succeeded")
	}
	got, e = b.conversationBinding(context.Background(), keys[1])
	if e != nil || got.SessionID != "id-1" {
		t.Fatal("cancelled write changed authority", got, e)
	}
}
