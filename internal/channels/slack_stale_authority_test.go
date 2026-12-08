package channels

import (
	"context"
	"strings"
	"testing"

	"otto/internal/channelmodel"
)

func TestSlackRecoveryNewestDurableAuthorityBlocksOlderAcrossRetry(t *testing.T) {
	for _, state := range []string{"archived", "exited", "detached", "equal-time"} {
		t.Run(state, func(t *testing.T) {
			b, r, s := bridgeFixture(t)
			old := bridgeRow(t, r, "older", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
			newest := bridgeRow(t, r, "invalid", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
			if state == "equal-time" && old.ID > newest.ID {
				old, newest = newest, old
			}
			if e := r.SetProviderSession(context.Background(), old.ID, "older-resumable"); e != nil {
				t.Fatal(e)
			}
			oldTime := "2026-01-01T00:00:01Z"
			newTime := "2026-01-01T00:00:02Z"
			if state == "equal-time" {
				oldTime = newTime
			}
			for id, stamp := range map[string]string{old.ID: oldTime, newest.ID: newTime} {
				if _, e := s.Writer.Exec("UPDATE sessions SET created_at=? WHERE id=?", stamp, id); e != nil {
					t.Fatal(e)
				}
			}
			switch state {
			case "archived":
				if _, e := s.Writer.Exec("UPDATE sessions SET archived=1 WHERE id=?", newest.ID); e != nil {
					t.Fatal(e)
				}
			case "exited":
				if _, e := s.Writer.Exec("UPDATE sessions SET status='exited' WHERE id=?", newest.ID); e != nil {
					t.Fatal(e)
				}
			case "detached":
				if _, e := b.manager.UpdateMeta(context.Background(), newest.ID, []byte(`{"channel_detached":true}`)); e != nil {
					t.Fatal(e)
				}
			}
			thread := "10.000001"
			k := bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread})
			for attempt := range 3 {
				b.unmap(k)
				if id, e := b.lookupSessionChecked(context.Background(), k); e != nil || id != "" {
					t.Fatalf("%s attempt %d resurrected older binding: id=%q error=%v", state, attempt, id, e)
				}
			}
			saved, e := r.Get(context.Background(), old.ID)
			if e != nil || strings.Contains(string(saved.Meta), `"channel_detached":true`) {
				t.Fatal("recovery changed older conversation ownership", saved, e)
			}
		})
	}
}
