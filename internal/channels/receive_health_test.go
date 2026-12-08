package channels

import (
	"encoding/json"
	"fmt"
	"otto/internal/channelmodel"
	"strings"
	"testing"
	"time"
)

func TestSourceListenerRejectedSendersDedupedCappedAndPreserved(t *testing.T) {
	r := NewListenerHealth()
	r.Rejected("w", channelmodel.Telegram, "1", nil)
	if len(r.Snapshot("w")) != 0 {
		t.Fatal("entry invented")
	}
	r.Begin("w", channelmodel.Telegram)
	name := "@alice"
	r.Rejected("w", channelmodel.Telegram, "111", &name)
	r.Rejected("w", channelmodel.Telegram, "222", nil)
	r.Rejected("w", channelmodel.Telegram, "111", &name)
	r.Rejected("w", channelmodel.Telegram, "  ", nil)
	s := r.Snapshot("w")[0]
	if len(s.RejectedSenders) != 2 || s.RejectedSenders[0].User != "111" || s.RejectedSenders[1].User != "222" || *s.RejectedSenders[0].Name != "@alice" {
		t.Fatal(s)
	}
	for i := 0; i < 15; i++ {
		r.Rejected("w", channelmodel.Telegram, fmt.Sprint("u", i), nil)
	}
	if len(r.Snapshot("w")[0].RejectedSenders) != 10 {
		t.Fatal("cap")
	}
	r.Begin("w", channelmodel.Telegram)
	s = r.Snapshot("w")[0]
	if len(s.RejectedSenders) != 10 {
		t.Fatal("reset")
	}
	raw, _ := json.Marshal(s)
	var value map[string]any
	_ = json.Unmarshal(raw, &value)
	if _, ok := value["rejected_senders"].([]any)[0].(map[string]any)["user"].(string); !ok {
		t.Fatal(string(raw))
	}
}
func TestSourceListenerHealthStateAndSupersededGeneration(t *testing.T) {
	r := NewListenerHealth()
	h := r.Begin("w", channelmodel.Slack)
	if r.Snapshot("w")[0].State != ListenerConnecting {
		t.Fatal("not connecting")
	}
	h.Failed("websocket connect timed out after 20s", false)
	s := r.Snapshot("w")[0]
	if s.State != ListenerReconnecting || s.Failures != 1 || *s.LastError != "websocket connect timed out after 20s" {
		t.Fatal(s)
	}
	h.Connected()
	s = r.Snapshot("w")[0]
	if s.State != ListenerConnected || s.Failures != 0 || s.ConnectedAt == nil || s.Detail != nil || s.LastError == nil {
		t.Fatal(s)
	}
	h.Event()
	if r.Snapshot("w")[0].LastEventAt == nil {
		t.Fatal("noevent")
	}
	h.Failed("apps.connections.open: invalid_auth", true)
	s = r.Snapshot("w")[0]
	if s.State != ListenerFailing || s.ConnectedAt != nil {
		t.Fatal(s)
	}
	old := r.Begin("x", channelmodel.Telegram)
	old.Event()
	current := r.Begin("x", channelmodel.Telegram)
	old.Failed("stream ended", false)
	s = r.Snapshot("x")[0]
	if s.State != ListenerConnecting || s.LastEventAt == nil {
		t.Fatal(s)
	}
	current.Connected()
	if r.Snapshot("x")[0].State != ListenerConnected {
		t.Fatal("newignored")
	}
}
func TestSourceListenerWaitingConflictSnapshotRemovalAndClipping(t *testing.T) {
	r := NewListenerHealth()
	r.WaitingForToken("w", channelmodel.Slack, "app token missing")
	r.Conflict("w", channelmodel.Telegram, "bot token already used by workspace 'Other'")
	snap := r.Snapshot("w")
	if len(snap) != 2 || snap[0].Channel != channelmodel.Slack || snap[0].State != ListenerWaitingForToken || snap[1].State != ListenerConflict {
		t.Fatal(snap)
	}
	raw, _ := json.Marshal(snap[0])
	var value map[string]any
	_ = json.Unmarshal(raw, &value)
	if value["state"] != "waiting_for_token" || value["channel"] != "slack" {
		t.Fatal(value)
	}
	if _, ok := value["generation"]; ok {
		t.Fatal(value)
	}
	r.Remove("w", channelmodel.Telegram)
	snap = r.Snapshot("w")
	if len(snap) != 1 || snap[0].Channel != channelmodel.Slack {
		t.Fatal(snap)
	}
	r.WaitingForToken("since", channelmodel.Slack, "app token is not saved")
	first := r.Snapshot("since")[0].Since
	time.Sleep(5 * time.Millisecond)
	r.WaitingForToken("since", channelmodel.Slack, "app token is not saved")
	if !r.Snapshot("since")[0].Since.Equal(first) {
		t.Fatal("since reset")
	}
	r.WaitingForToken("since", channelmodel.Slack, "bot token is not saved")
	if !r.Snapshot("since")[0].Since.After(first) {
		t.Fatal("newreason oldsince")
	}
	h := r.Begin("clip", channelmodel.Slack)
	h.Failed(strings.Repeat("x", 1000), false)
	if len([]rune(*r.Snapshot("clip")[0].Detail)) != 301 {
		t.Fatal("clip")
	}
}
