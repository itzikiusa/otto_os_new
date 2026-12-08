package activityruntime

import (
	"context"
	"otto/internal/events"
	"otto/internal/notifications"
	"testing"
)

// Exercise the actual authenticated hook ingest, persistence and event bus.
// No provider process, elapsed-time sleep or production profile is involved.
func TestInactivityHookDoesNotInventAttention(t *testing.T) {
	for _, status := range []string{"idle", "running"} {
		for _, payload := range []string{
			`{"hook_event_name":"Notification","notification_type":"idle_prompt","message":"Session has been inactive for twenty minutes"}`,
			`{"hook_event_name":"Notification","notification_type":"idle_prompt"}`,
			`{"hook_event_name":"Notification","message":"Claude is waiting for your input"}`,
		} {
			t.Run(status+"/"+payload, func(t *testing.T) {
				svc, session := activityServiceFixture(t)
				ctx := context.Background()
				if _, e := svc.store.Writer.Exec(`UPDATE sessions SET status=? WHERE id=?`, status, session.ID); e != nil {
					t.Fatal(e)
				}
				token, e := svc.manager.MintIngestToken(session.ID)
				if e != nil {
					t.Fatal(e)
				}
				rx := svc.events.Subscribe()
				defer rx.Close()
				svc.IngestClaude(ctx, session.ID, token, normalizerValue(t, payload))
				for {
					ev, e := rx.TryRecv()
					if e != nil {
						break
					}
					if a, ok := ev.(events.SessionAttention); ok {
						t.Fatalf("inactivity-only hook invented attention: %+v", a)
					}
				}
				rows, e := svc.notifications.Repo().List(ctx, 50, notifications.Access{})
				if e != nil {
					t.Fatal(e)
				}
				for _, n := range rows {
					if n.SourceKey != nil && *n.SourceKey == "session:"+session.ID+":waiting" {
						t.Fatal("inactivity-only hook invented a waiting notice")
					}
				}
			})
		}
	}
}

func TestActualPromptHookStillRaisesAttention(t *testing.T) {
	for _, payload := range []string{
		`{"hook_event_name":"Notification","notification_type":"permission_prompt","message":"Claude needs permission to use Bash"}`,
		`{"hook_event_name":"Notification","notification_type":"elicitation_dialog","message":"Which environment should I use?"}`,
		`{"hook_event_name":"Notification","message":"Tool failed: authentication required"}`,
		`{"hook_event_name":"Notification","message":"Agent is blocked on your approval"}`,
	} {
		t.Run(payload, func(t *testing.T) {
			svc, session := activityServiceFixture(t)
			ctx := context.Background()
			token, e := svc.manager.MintIngestToken(session.ID)
			if e != nil {
				t.Fatal(e)
			}
			rx := svc.events.Subscribe()
			defer rx.Close()
			svc.IngestClaude(ctx, session.ID, token, normalizerValue(t, payload))
			for {
				ev, e := rx.TryRecv()
				if e != nil {
					t.Fatal("real user prompt did not raise attention")
				}
				if a, ok := ev.(events.SessionAttention); ok {
					if a.SessionID != session.ID || a.Reason != "prompt" {
						t.Fatal(a)
					}
					break
				}
			}
		})
	}
}
